package main

import (
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fixtures are real hits, recorded by a small session against the four operators under Delve:
// each hit with what Delve answered to every question the tracer asked. A question that is not in
// the recording fails, so a change in what the tracer reads needs a new recording.

type opdRecEvent struct {
	Marker opdMarker     `json:"m"`
	Fn     string        `json:"fn"`
	File   string        `json:"file"`
	Line   int           `json:"line"`
	Vars   []dlvVariable `json:"vars"`
	AtUS   int64         `json:"at"`
	G      int64         `json:"g"`
	Args   []dlvVariable `json:"args"`
	Stack  []dlvStackframe
	Evals  map[string]struct {
		V   *dlvVariable `json:"v"`
		Err string       `json:"err"`
	} `json:"evals"`
	CostUS int64 `json:"cost"`
}

type opdRecording struct {
	Operator string          `json:"operator"`
	BuildDir string          `json:"buildDir"`
	Ctls     []opdController `json:"ctls"`
	Funcs    []string        `json:"funcs"`
	Groups   map[string]bool `json:"groups"`
	Events   []opdRecEvent   `json:"events"`
	Live     []struct {
		AtUS int64          `json:"at"`
		Ref  opdObjRef      `json:"ref"`
		Doc  map[string]any `json:"doc"`
	} `json:"live"`
}

func opdRecorded(t *testing.T, name string) *opdRecording {
	t.Helper()
	return opdRecordedAt(t, "testdata/opdebug/trace/"+name+".json.gz")
}

func opdRecordedAt(t *testing.T, file string) *opdRecording {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	r := &opdRecording{}
	if err := json.NewDecoder(gz).Decode(r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (t *opdPassTracer) drain() {
	for {
		t.mu.Lock()
		busy := t.works
		t.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(200 * time.Microsecond)
	}
}

// opdReplay feeds a recording to a tracer and returns the passes that ended, oldest first.
func opdReplay(t *testing.T, r *opdRecording) (*opdPassTracer, []*opdPass) {
	t.Helper()
	var mu sync.Mutex
	var ended []*opdPass
	live := map[string][]map[string]any{}
	key := func(ref opdObjRef) string { return ref.Kind + "/" + ref.NS + "/" + ref.Name }
	for _, l := range r.Live {
		live[key(l.Ref)] = append(live[key(l.Ref)], l.Doc)
	}
	var lastDoc = map[string]map[string]any{}
	tr := newOpdTrace(opdTraceDeps{Target: k3dDebugTarget{BuildDir: r.BuildDir, Cluster: "lab"}, Controllers: r.Ctls,
		Funcs: func(string) []string { return r.Funcs },
		Live: func(_ context.Context, ref opdObjRef) (map[string]any, error) {
			mu.Lock()
			defer mu.Unlock()
			k := key(ref)
			if l := live[k]; len(l) > 0 {
				lastDoc[k], live[k] = l[0], l[1:]
			}
			if lastDoc[k] == nil {
				return nil, errors.New("not found")
			}
			return lastDoc[k], nil
		},
		OnPass: func(p *opdPass) {
			if p.DurMs >= 0 {
				mu.Lock()
				ended = append(ended, p)
				mu.Unlock()
			}
		}})
	var steps []opdStep
	for _, c := range r.Ctls {
		steps = append(steps, c.Steps...)
	}
	tr.Markers(r.Groups, steps)
	t0 := time.Now()
	tr.t0 = t0
	missing := 0
	for i := range r.Events {
		e := &r.Events[i]
		th := &dlvThread{GoroutineID: e.G, File: e.File, Line: e.Line, Function: &dlvFunction{Name: e.Fn}, BreakpointInfo: &dlvBreakpointInfo{Variables: e.Vars}}
		tr.Hit(t.Context(), opdHit{Marker: &e.Marker, Thread: th, At: t0.Add(time.Duration(e.AtUS) * time.Microsecond), G: e.G,
			Eval: func(x string, c dlvLoadConfig) (dlvVariable, error) {
				k := fmt.Sprintf("%s@%d,%d,%d,%d,%v", x, c.MaxVariableRecurse, c.MaxStringLen, c.MaxArrayValues, c.MaxStructFields, c.FollowPointers)
				v, ok := e.Evals[k]
				if !ok {
					if missing++; missing < 5 {
						t.Errorf("%s asks for %s, which is not in the recording", e.Marker.ID, k)
					}
					return dlvVariable{}, errors.New("not recorded")
				}
				if v.V == nil {
					return dlvVariable{}, errors.New(v.Err)
				}
				return *v.V, nil
			},
			Stack: func(int) ([]dlvStackframe, error) { return e.Stack, nil },
			Args:  func(dlvLoadConfig) ([]dlvVariable, error) { return e.Args, nil }})
		tr.Paused(e.G, time.Duration(e.CostUS)*time.Microsecond)
		tr.drain()
	}
	want := 0
	for _, p := range tr.passes {
		if p.ended {
			want++
		}
	}
	for i := 0; i < 500; i++ {
		mu.Lock()
		n := len(ended)
		mu.Unlock()
		if n >= want {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	slices.SortFunc(ended, func(a, b *opdPass) int { return int(a.Start - b.Start) })
	return tr, ended
}

func TestOpdTraceNames(t *testing.T) {
	for in, want := range map[string]string{
		"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue.(*priorityqueue[go.shape.struct { k8s.io/apimachinery/pkg/types.NamespacedName }]).AddWithOpts": "priorityqueue.(*priorityqueue).AddWithOpts",
		"github.com/percona/percona-postgresql-operator/v3/internal/postgres.Executor.Exec":                                                                          "postgres.Executor.Exec",
		"pxc.(*ReconcilePerconaXtraDBCluster).deploy": "pxc.(*ReconcilePerconaXtraDBCluster).deploy",
	} {
		if got := opdTraceShort(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

func TestOpdTraceBSON(t *testing.T) {
	str := func(s string) []byte {
		b := binary.LittleEndian.AppendUint32(nil, uint32(len(s)+1))
		return append(append(b, s...), 0)
	}
	doc := func(parts ...[]byte) []byte {
		var body []byte
		for _, p := range parts {
			body = append(body, p...)
		}
		return append(append(binary.LittleEndian.AppendUint32(nil, uint32(len(body)+5)), body...), 0)
	}
	el := func(typ byte, key string, val []byte) []byte {
		return append(append([]byte{typ}, key+"\x00"...), val...)
	}
	b := doc(el(2, "createUser", str("monitor")), el(2, "pwd", str("hunter2")),
		el(4, "roles", doc(el(3, "0", doc(el(2, "role", str("clusterMonitor")), el(2, "db", str("admin")))))), el(16, "n", []byte{1, 0, 0, 0}), el(8, "ok", []byte{1}))
	got := opdTraceBSON(b)
	want := `{createUser: "monitor", pwd: "` + k8sMasked + `", roles: [{role: "clusterMonitor", db: "admin"}], n: 1, ok: true}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	for n := range b { // a command that was read in part must not crash, nor show the password
		if s := opdTraceBSON(b[:n]); strings.Contains(s, "hunter") {
			t.Errorf("%d bytes: %s", n, s)
		}
	}
}

func TestOpdTraceMask(t *testing.T) {
	for _, s := range []string{
		"ALTER USER 'monitor'@'%' IDENTIFIED BY 'hunter2' RETAIN CURRENT PASSWORD",
		"ALTER USER 'monitor'@'%' IDENTIFIED WITH caching_sha2_password AS 'hunter2'",
		"CHANGE REPLICATION SOURCE TO\n\tSOURCE_USER='replication',\n\tSOURCE_PASSWORD='hunter2', SOURCE_HOST='a'",
		"SET PASSWORD FOR 'root'@'%' = 'hunter2'",
		`ALTER ROLE "app" PASSWORD 'SCRAM-SHA-256$4096:hunter2$abc:def'`,
	} {
		if got := opdTraceStmt(s); strings.Contains(got, "hunter2") {
			t.Errorf("not masked: %s", got)
		}
	}
	for _, c := range [][]string{
		{"mysql", "--database", "performance_schema", "-phunter2", "-u", "operator", "-h", "a", "-e", "SELECT 1"},
		{"mongosh", "-u", "x", "-p", "hunter2", "--eval", "db.stats()"},
		{"mysql", "--password=hunter2"},
		{"sh", "-c", "mysql -uroot -phunter2 -e 'select 1'"},
	} {
		if got := opdTraceCommand(c); strings.Contains(got, "hunter2") {
			t.Errorf("not masked: %s", got)
		}
	}
	if got := opdTraceCommand([]string{"cat", "/var/lib/mysql/clusterset-recovery"}); got != "cat /var/lib/mysql/clusterset-recovery" {
		t.Errorf("changed: %s", got)
	}
	if got := opdTraceStmt("SELECT  MEMBER_HOST FROM\n replication_group_members"); got != "SELECT MEMBER_HOST FROM replication_group_members" {
		t.Errorf("changed: %s", got)
	}
}

// A write is seldom the whole object: the server's own fields and defaults must not look removed.
func TestOpdTraceAsked(t *testing.T) {
	doc := func(s string) any { return opdTracePlain(opdTraceJSON(s)) }
	before := doc(`{"spec":{"replicas":3,"template":{"annotations":{"hash":"a","old":"x"},"containers":[{"name":"pxc","image":"i:1","imagePullPolicy":"Always","mem":"1Gi"},{"name":"logs","image":"l"}]}}}`)
	after := doc(`{"spec":{"replicas":3,"template":{"annotations":{"hash":"b"},"containers":[{"name":"pxc","image":"i:1","imagePullPolicy":"Always","mem":"1Gi"},{"name":"logs","image":"l"}]}}}`)
	sent := doc(`{"spec":{"replicas":3,"template":{"annotations":{"hash":"b"},"containers":[{"name":"logs","image":"l"},{"name":"pxc","image":"i:1","mem":"1024Mi"}]}}}`)
	got := opdTraceChanges(before, opdTraceAsked(sent, before, after, true, false))
	want := []opdTraceChange{{"spec.template.annotations.hash", "a", "b"}, {"spec.template.annotations.old", "x", ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("full write: %+v", got)
	}
	// Not known what came of it: what is missing is taken to be left alone.
	got = opdTraceChanges(before, opdTraceAsked(sent, before, nil, false, false))
	if len(got) != 2 || got[0].Path != "spec.template.annotations.hash" || got[1].Path != "spec.template.containers[pxc].mem" {
		t.Errorf("after unknown: %+v", got)
	}
	// A patch names only what it wants; null takes away.
	patch := doc(`{"spec":{"template":{"annotations":{"old":null,"new":"1"}}}}`)
	got = opdTraceChanges(before, opdTraceAsked(patch, before, nil, false, true))
	if len(got) != 2 || got[0].Path != "spec.template.annotations.new" || got[1].B != "" {
		t.Errorf("patch: %+v", got)
	}
	if p := opdTraceMergePatch(before, after); !reflect.DeepEqual(p, doc(`{"spec":{"template":{"annotations":{"hash":"b","old":null}}}}`)) {
		t.Errorf("merge patch: %v", p)
	}
}

func TestOpdReturnAddrs(t *testing.T) {
	if got := opdReturnAddrs([]uint64{100, 200, 300, 90, 190, 290}); !slices.Equal(got, []uint64{100, 200, 300}) {
		t.Errorf("%v", got)
	}
	if got := opdReturnAddrs([]uint64{100, 200}); len(got) != 2 {
		t.Errorf("%v", got)
	}
}

func opdCallOf(p *opdPass, verb, kind, name string) *opdCall {
	for i := range p.Calls {
		if c := &p.Calls[i]; c.Verb == verb && c.Kind == kind && (name == "" || c.Name == name) {
			return c
		}
	}
	return nil
}

func opdDiffHas(c *opdCall, op, text string) bool {
	return c != nil && slices.ContainsFunc(c.Diff, func(l opdDiffLine) bool { return l.Op == op && strings.Contains(l.Text, text) })
}

// Nothing that goes to a page or a disk may hold a password: every value of every pass is searched.
func opdNoSecrets(t *testing.T, ps []*opdPass) {
	t.Helper()
	b, _ := json.Marshal(ps)
	s := string(b)
	for _, bad := range []string{"BEGIN PRIVATE", "BEGIN RSA", "SCRAM-SHA-256$4096", "IDENTIFIED BY '" + "o"} {
		if strings.Contains(s, bad) {
			t.Errorf("a secret came through: %s", bad)
		}
	}
	for _, p := range ps {
		for _, c := range p.Calls {
			if c.Kind != "Secret" {
				continue
			}
			for _, y := range []string{c.Before, c.Sent} {
				in := false
				for _, l := range strings.Split(y, "\n") {
					if in = l == "data:" || in && strings.HasPrefix(l, "  "); in && l != "data:" && !strings.Contains(l, k8sMasked) && !strings.HasSuffix(l, `: ""`) {
						t.Errorf("Secret %s: %s", c.Name, l)
					}
				}
			}
		}
	}
}

func TestOpdTracePSMDB(t *testing.T) {
	tr, ps := opdReplay(t, opdRecorded(t, "psmdb"))
	if len(ps) != 2 {
		t.Fatalf("%d passes", len(ps))
	}
	opdNoSecrets(t, ps)
	a, b := ps[0], ps[1]
	if a.Object != "default/odpsmdb" || a.Controller != "psmdb-controller" || a.How != "traced" || len(a.ReconcileID) != 36 || a.Goroutine == 0 {
		t.Errorf("pass: %+v", a)
	}
	if a.Why.How != "traced" || a.Why.Kind != "change" || a.Why.Text != "PerconaServerMongoDB odpsmdb changed (its spec: generation 3 to 4)" || a.Why.UID == "" {
		t.Errorf("why: %+v", a.Why)
	}
	if a.Did != "Updated ConfigMap odpsmdb-rs0-mongod and StatefulSet odpsmdb-rs0" || a.Tone != "ok" || a.Class != "changes" || a.Requeue != "after 5s" || a.Returned != "Result{RequeueAfter: 5s}, err = nil" {
		t.Errorf("did %q tone %s requeue %q returned %q", a.Did, a.Tone, a.Requeue, a.Returned)
	}
	// The status is written in a deferred function: it belongs to the pass, and so does its time.
	if c := opdCallOf(a, "StatusUpdate", "PerconaServerMongoDB", "odpsmdb"); c == nil || c.Step != "updateStatus" || c.DurUS <= 0 {
		t.Errorf("status write: %+v", c)
	}
	sts := opdCallOf(a, "Update", "StatefulSet", "odpsmdb-rs0")
	if !opdDiffHas(sts, "-", "configuration-hash: a75c0aa5") || !opdDiffHas(sts, "+", "configuration-hash: 4e97a6fd") {
		t.Fatalf("the StatefulSet's diff: %+v", sts)
	}
	n := 0
	for _, l := range sts.Diff {
		if l.Op == "-" || l.Op == "+" {
			n++
		}
	}
	if n != 4 { // the hash and the last configuration: no defaults, no server fields
		t.Errorf("%d changed lines, want 4: %+v", n, sts.Diff)
	}
	if sts.Step != "reconcileStatefulSet" || !strings.HasPrefix(sts.File, "pkg/") || sts.Line == 0 || !strings.Contains(sts.Kubectl, "kubectl replace") {
		t.Errorf("the write's place: %s %s:%d %q", sts.Step, sts.File, sts.Line, sts.Kubectl)
	}
	if cm := opdCallOf(a, "Update", "ConfigMap", "odpsmdb-rs0-mongod"); !opdDiffHas(cm, "+", "slowOpThresholdMs: 150") {
		t.Errorf("the ConfigMap's diff: %+v", cm)
	}
	ran := 0
	for _, c := range a.Calls {
		if c.Group == "db" {
			ran++
			if !strings.HasPrefix(c.Text, "admin: {") || !strings.HasPrefix(c.Host, "odpsmdb-rs0-0.odpsmdb-rs0.default:27017") {
				t.Errorf("command %q on %q", c.Text, c.Host)
			}
		}
	}
	if ran != 11 {
		t.Errorf("%d commands", ran)
	}
	// The next pass deletes the pods, because of what the first one wrote.
	if b.Tone != "warn" || !strings.HasPrefix(b.Did, "Deleted Pod odpsmdb-rs0-2") {
		t.Errorf("second: %q %s", b.Did, b.Tone)
	}
	var chain []string
	for _, c := range b.Chain {
		chain = append(chain, c.Label)
	}
	want := []string{"StatefulSet odpsmdb-rs0: configuration-hash a75c0aa5 → 4e97a6fd", "Pod odpsmdb-rs0-2 deleted", "Pod odpsmdb-rs0-0 deleted", "Pod odpsmdb-rs0-1 deleted"}
	if got := strings.Join(chain, "|"); !strings.Contains(got, strings.Join(want, "|")) {
		t.Errorf("chain: %q", chain)
	}
	if !strings.Contains(b.Story, "An earlier pass had changed the pod template: StatefulSet odpsmdb-rs0: configuration-hash a75c0aa5 → 4e97a6fd.") {
		t.Errorf("story: %s", b.Story)
	}
	depth := map[string]int{}
	for _, s := range b.Steps {
		depth[s.Step] = s.Depth
		if s.DurUS < 0 || s.StartUS < 0 || float64(s.StartUS+s.DurUS) > b.DurMs*1000+1 {
			t.Errorf("step %s is outside its pass: %d+%d", s.Step, s.StartUS, s.DurUS)
		}
	}
	if depth["reconcileReplsets"] != 0 || depth["reconcileStatefulSet"] != 1 || depth["smartUpdate"] != 2 {
		t.Errorf("nesting: %v", depth)
	}
	if b.Markers < 10 || b.PausedUS <= 0 {
		t.Errorf("markers %d paused %d", b.Markers, b.PausedUS)
	}
	if !strings.Contains(a.By[0].Text, "kubectl replace -f -") || !strings.Contains(a.By[1].Text, "trace t1 github.com/percona/percona-server-mongodb-operator") {
		t.Errorf("by hand: %+v", a.By)
	}
	d := opdComparePasses(a, b)
	if !strings.Contains(d.Says, "The first pass updated ConfigMap odpsmdb-rs0-mongod and StatefulSet odpsmdb-rs0, the second deleted Pod odpsmdb-rs0-2") {
		t.Errorf("says: %s", d.Says)
	}
	del := false
	for _, r := range d.Rows {
		del = del || r.What == "call" && r.Name == "Delete Pod odpsmdb-rs0-2" && r.A == "not in this pass" && r.Tone == "warn"
	}
	if !del {
		t.Errorf("rows: %+v", d.Rows)
	}
	if d := opdComparePasses(a, a); len(d.Rows) != 0 || d.Says != "The two passes did the same." {
		t.Errorf("a pass against itself: %+v", d)
	}
	if got := tr.Get(b.ID); got == nil || got.Did != b.Did || len(tr.List()) != 2 || tr.List()[0].ID != b.ID {
		t.Error("Get or List")
	}
	tr.Clear()
	if len(tr.List()) != 0 {
		t.Error("Clear")
	}
}

func TestOpdTracePS(t *testing.T) {
	_, ps := opdReplay(t, opdRecorded(t, "ps"))
	if len(ps) != 2 {
		t.Fatalf("%d passes", len(ps))
	}
	opdNoSecrets(t, ps)
	if q := ps[0]; q.Class != "quiet" || q.Did != "No change" || q.Writes != 0 {
		t.Errorf("quiet pass: %q %s %d", q.Did, q.Class, q.Writes)
	}
	p := ps[1]
	c := opdCallOf(p, "Patch", "StatefulSet", "odps-haproxy")
	if !opdDiffHas(c, "-", "replicas: 3") || !opdDiffHas(c, "+", "replicas: 2") || opdDiffHas(c, "-", "podManagementPolicy") {
		t.Errorf("a merge patch: %+v", c)
	}
	// SQL that runs through exec is one call, and knows its pod.
	sql, inner := 0, 0
	for _, c := range p.Calls {
		if c.Group == "db" {
			sql++
			if !strings.HasPrefix(c.Text, "SELECT") && !strings.HasPrefix(c.Text, "SHOW") || !strings.HasPrefix(c.Name, "odps-mysql-") || c.Host == "" {
				t.Errorf("statement: %+v", c)
			}
		}
		if c.Group == "exec" && strings.HasPrefix(c.Text, "mysql ") && strings.Contains(c.Text, "replication_group_members") {
			inner++
		}
	}
	if sql == 0 || inner != 0 {
		t.Errorf("%d statements, %d of them counted twice", sql, inner)
	}
	if c := opdCallOf(p, "Run", "Pod", ""); c == nil || c.Err != "command terminated with exit code 1" || c.Text != "cat /var/lib/mysql/clusterset-recovery" {
		t.Errorf("exec: %+v", c)
	}
	if c := opdCallOf(p, "Delete", "StatefulSet", "odps-orc"); c == nil || !strings.Contains(c.Err, "not found") {
		t.Errorf("delete: %+v", c)
	}
}

func TestOpdTracePG(t *testing.T) {
	_, ps := opdReplay(t, opdRecorded(t, "pg"))
	if len(ps) != 3 {
		t.Fatalf("%d passes", len(ps))
	}
	opdNoSecrets(t, ps)
	by := map[string]*opdPass{}
	for _, p := range ps {
		if by[p.Controller] == nil {
			by[p.Controller] = p
		}
	}
	outer, inner := by["perconapgcluster"], by["postgrescluster-controller"]
	if outer.Why.Text != "PerconaPGCluster odpg changed (its status or metadata, not its spec)" || outer.Why.How != "traced" {
		t.Errorf("why: %+v", outer.Why) // somebody annotated it: not the operator's own write
	}
	if inner.Why.Text != "PostgresCluster odpg changed by the operator's own write (its status or metadata, not its spec)" {
		t.Errorf("why: %+v", inner.Why)
	}
	// Server-side apply sends every object every time; what was there already is not a change.
	if inner.Did != "No change" || inner.Class != "quiet" {
		t.Errorf("did %q", inner.Did)
	}
	applies, psql := 0, 0
	for _, c := range inner.Calls {
		if c.Verb == "Patch" {
			applies++
			if !c.Noop || c.Sent == "" || c.Kind == "" || c.Name == "" {
				t.Errorf("apply of %s %s: noop %v, %d bytes sent", c.Kind, c.Name, c.Noop, len(c.Sent))
			}
		}
		if c.Group == "db" {
			psql++
			if c.Text == "psql" || c.Text == "" {
				t.Errorf("no statement: %+v", c)
			}
		}
	}
	if applies < 30 || psql != 4 {
		t.Errorf("%d applies, %d statements", applies, psql)
	}
}

// What the fixtures do not have: panics, stops, goroutines, line markers, passes that overlap.
func TestOpdTraceEdges(t *testing.T) {
	ctl := opdController{Name: "c", Kind: "Thing", Reconcile: "x/y.(*R).Reconcile", Steps: []opdStep{{ID: "a", Name: "A", Func: "y.(*R).a", From: "curated"}}}
	done := make(chan *opdPass, 10)
	tr := newOpdTrace(opdTraceDeps{Controllers: []opdController{ctl}, OnPass: func(p *opdPass) {
		if p.DurMs >= 0 {
			done <- p
		}
	}})
	ms := tr.Markers(map[string]bool{"step": true, "api": true}, ctl.Steps)
	find := func(id string) *opdMarker {
		for i := range ms {
			if ms[i].ID == id {
				return &ms[i]
			}
		}
		t.Fatalf("no marker %s", id)
		return nil
	}
	if tr.Markers(map[string]bool{}, ctl.Steps) != nil {
		t.Error("markers with every group off")
	}
	tr.Markers(map[string]bool{"step": true, "api": true}, ctl.Steps)
	at := tr.t0
	parent := map[int64]string{7: "1"}
	hit := func(id string, g int64, wait time.Duration) {
		at = at.Add(wait)
		var m *opdMarker
		if strings.HasPrefix(id, "src:") {
			m = &opdMarker{ID: id, Kind: "trace", Exprs: []string{"n", "password"}}
		} else {
			m = find(id)
		}
		th := &dlvThread{GoroutineID: g, Line: 12, File: "/src/a.go", Function: &dlvFunction{Name: m.Func}, BreakpointInfo: &dlvBreakpointInfo{Variables: []dlvVariable{
			{Name: "n", Type: "int", Kind: 2, Value: "3"}, {Name: "password", Type: "string", Kind: dkString, Value: "hunter2", Len: 7}}}}
		if strings.Contains(m.Func, "client.(") {
			th.BreakpointInfo.Variables = nil
		}
		tr.Hit(t.Context(), opdHit{Marker: m, Thread: th, At: at, G: g, Eval: func(e string, _ dlvLoadConfig) (dlvVariable, error) {
			if e == "runtime.curg.parentGoid" && parent[g] != "" {
				return dlvVariable{Kind: 11, Value: parent[g]}, nil
			}
			return dlvVariable{}, errors.New("no")
		}})
		at = at.Add(2 * time.Millisecond) // the pause
		tr.Paused(g, 2*time.Millisecond)
	}
	const rec, a, del = "fn:x/y.(*R).Reconcile", "fn:y.(*R).a", "fn:" + opdCtrlClient + "Delete"
	hit(a, 1, 0) // before any pass: nothing to put it in
	if tr.PassOf(1) != nil {
		t.Error("a pass out of nowhere")
	}
	hit(rec, 1, time.Millisecond)
	hit(a, 1, 10*time.Millisecond)
	hit("src:a.go:12", 1, time.Millisecond)
	hit(del, 7, time.Millisecond) // a goroutine the pass started
	hit(del+"@return", 7, 5*time.Millisecond)
	if p := tr.PassOf(1); p == nil || len(p.Steps) != 2 || p.Steps[0].DurUS != -1 {
		t.Fatalf("under way: %+v", p)
	}
	hit(a+"@return", 1, 10*time.Millisecond)
	hit(rec+"@return", 1, time.Millisecond)
	p := <-done
	if p.DurMs != 28 || p.PausedUS != 14000 {
		t.Errorf("the pauses are not the operator's time: %v ms, paused %d", p.DurMs, p.PausedUS)
	}
	if p.Steps[0].DurUS != 17000 || p.Steps[1].Depth != 1 {
		t.Errorf("steps: %+v", p.Steps)
	}
	if v := p.Steps[1].Values; len(v) != 2 || v[0].Value != "3" || strings.Contains(v[1].Value, "hunter2") {
		t.Errorf("values: %+v", v)
	}
	if len(p.Calls) != 1 || p.Calls[0].Step != "a" || p.Calls[0].DurUS != 5000 {
		t.Errorf("the goroutine's call: %+v", p.Calls)
	}
	if s := tr.SinceStop(); len(s) != 1 || len(tr.SinceStop()) != 0 {
		t.Errorf("since the stop: %+v", s)
	}
	// A panic: no return is seen, and the next pass on the goroutine shows it.
	hit(rec, 1, time.Second)
	hit(a, 1, time.Millisecond)
	tr.StopInPass(1)
	hit(rec, 1, time.Second)
	if p := <-done; p.Class != "errors" || !p.Stopped || p.Steps[0].DurUS != -1 || strings.Contains(p.Story, "It took") {
		t.Errorf("cut short: %+v", p)
	}
	hit(rec+"@return", 1, time.Millisecond)
	if p := <-done; p.Stopped || p.Tone != "quiet" {
		t.Errorf("after it: %+v", p)
	}
	for i := 0; i < opdTraceKeep+20; i++ {
		hit(rec, 1, time.Millisecond)
		hit(rec+"@return", 1, time.Millisecond)
		<-done
	}
	if n := len(tr.List()); n > opdTraceKeep {
		t.Errorf("%d passes kept", n)
	}
}

// The marker set against the functions the four operators really have.
func TestOpdTraceMarkers(t *testing.T) {
	want := map[string][]string{
		"psmdb": {"operation.(*Command).Execute", "clientcmd.(*client).Exec"},
		"ps":    {"db.(*db).exec", "clientcmd.(*client).Exec"},
		"pg":    {"postgres.Executor.Exec", "clientcmd.(*Client).Exec", "runtime.NewPodExecutor.func1"},
		"pxc":   {"sql.(*DB).QueryContext", "sql.(*Tx).ExecContext", "clientcmd.(*client).Exec"},
	}
	for name, fns := range want {
		r := opdRecorded(t, name)
		tr := newOpdTrace(opdTraceDeps{Controllers: r.Ctls, Funcs: func(string) []string { return r.Funcs }})
		ids := map[string]opdMarker{}
		for _, m := range tr.Markers(map[string]bool{"step": true, "api": true, "db": true, "exec": true}, nil) {
			if _, twice := ids[m.ID]; twice || strings.Contains(m.Func, "[") {
				t.Errorf("%s: %s", name, m.ID)
			}
			ids[m.ID] = m
		}
		for _, f := range append(fns, "client.(*client).Patch", "client.(*subResourceClient).Update") {
			n := 0
			for id := range ids {
				if s := opdTraceShort(strings.TrimPrefix(id, "fn:")); s == f || s == f+"@return" {
					n++
				}
			}
			if n != 2 {
				t.Errorf("%s: %s has %d markers, want its entry and its returns", name, f, n)
			}
		}
		for _, f := range []string{"priorityqueue.(*priorityqueue).AddWithOpts", "handler.(*enqueueRequestForOwner).Update"} {
			if !slices.ContainsFunc(r.Funcs, func(x string) bool { return opdTraceShort(x) == f }) {
				t.Errorf("%s has no %s", name, f)
			}
		}
		for id := range ids {
			if strings.HasSuffix(id, "client.(*client).Get") {
				t.Errorf("%s: reads are off", name)
			}
		}
	}
}

func TestOpdTracePXC(t *testing.T) {
	_, ps := opdReplay(t, opdRecorded(t, "pxc"))
	if len(ps) != 2 {
		t.Fatalf("%d passes", len(ps))
	}
	opdNoSecrets(t, ps)
	p, q := ps[0], ps[1]
	if p.Did != "Updated ConfigMap odpxc-pxc and StatefulSet odpxc-pxc, deleted Pod odpxc-pxc-2 and Pod odpxc-pxc-0" || p.Tone != "warn" || q.Class != "quiet" {
		t.Errorf("did %q and %q", p.Did, q.Did)
	}
	if !strings.Contains(p.Story, "StatefulSet odpxc-pxc: configuration-hash 3696fa8c → 699fe022") || !strings.Contains(p.Story, "It asked to run again after 5s.") {
		t.Errorf("story: %s", p.Story)
	}
	if c := opdCallOf(p, "Update", "ConfigMap", "odpxc-pxc"); !opdDiffHas(c, "+", "max_connections=333") {
		t.Errorf("the my.cnf: %+v", c)
	}
	for _, c := range p.Chain {
		if c.How != "traced" || strings.Contains(c.Label, "deleted") && (c.Call == "" || c.Line == 0) {
			t.Errorf("chain: %+v", c)
		}
	}
	params, both := false, []string{}
	for _, c := range q.Calls {
		params = params || c.Text == "SELECT User_attributes FROM mysql.user WHERE user='root'" && c.Host == "odpxc-pxc-unready.default:3306" && c.Step == "reconcileUsers"
		if c.Group == "exec" { // two goroutines of an errgroup, at the same time
			both = append(both, c.Name)
			if c.Step != "reconcileUsers" || c.DurUS <= 0 {
				t.Errorf("exec: %+v", c)
			}
		}
	}
	if !params || len(both) != 2 {
		t.Errorf("statement with its parameter: %v, execs %v", params, both)
	}
	d := opdComparePasses(p, q)
	if !strings.Contains(d.Says, "the second changed nothing") {
		t.Errorf("says: %s", d.Says)
	}
}

func TestOpdTraceHostWords(t *testing.T) {
	for host, want := range map[string]string{
		"":                        "the database",
		"odpxc-pxc-0:33062":       "odpxc-pxc-0",
		"db-rs0-0.db-rs0.x:27017": "db-rs0-0.db-rs0.x",
		"db-rs0-0.db-rs0.x:27017,db-rs0-1.db-rs0.x:27017,db-rs0-2.db-rs0.x:27017": "the 3 members of db-rs0",
	} {
		if got := opdTraceHostWords(host); got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
	}
}

// What was not read of an object must not be told as taken away, nor copied as a command.
func TestOpdTracePartial(t *testing.T) {
	live := func(conf, rv string) map[string]any {
		return map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "c", "namespace": "d", "resourceVersion": rv}, "data": map[string]any{"mongod.conf": conf}}
	}
	run := func(after map[string]any) opdCall {
		tr := newOpdTracer(opdTraceDeps{Live: func(context.Context, opdObjRef) (map[string]any, error) { return after, nil }}).(*opdPassTracer)
		p := &opdTPass{p: &opdPass{Calls: []opdCall{{ID: "1", Group: "api", Verb: "Update", Kind: "ConfigMap", NS: "d", Name: "c"}}}}
		// Only its name was read in time.
		obj := dlvVariable{Kind: dkStruct, Type: "v1.ConfigMap", Children: []dlvVariable{{Name: "ObjectMeta", Kind: dkStruct, Type: "v1.ObjectMeta", Children: []dlvVariable{{Name: "Name", Kind: dkString, Type: "string", Value: "c", Len: 1}}}}}
		tr.settle(p, &opdTWrite{verb: "Update", how: "full", ref: opdObjRef{APIVersion: "v1", Kind: "ConfigMap", NS: "d", Name: "c", RV: "10"}, afterRV: "11", live: live("a: 1\n", "10"), obj: &obj, partial: true})
		return p.p.Calls[0]
	}
	c := run(live("a: 2\n", "11"))
	if text := opdTraceDiffText(c.Diff); !strings.Contains(text, "a: 2") || !strings.Contains(text, "a: 1") || !strings.Contains(c.Text, "after the write") || !strings.Contains(c.Kubectl, "a: 2") {
		t.Errorf("known after: %q, %q\n%s", c.Text, c.Kubectl, text)
	}
	c = run(nil)
	if len(c.Diff) != 0 || c.Sent != "" || c.Kubectl != "" || c.Text == "" {
		t.Errorf("not known: %+v", c)
	}
}

// A marker set by hand takes the place of a ready-made one. When it goes, or only waits for Step, the
// step is traced again; a stop that is armed there reads along.
func TestOpdMissing(t *testing.T) {
	step := func(id string) *opdMarker { return &opdMarker{ID: id, Kind: "trace", Group: "step"} }
	hand := &opdMarker{ID: "fn:c", Kind: "trace"}
	stop := &opdMarker{ID: "fn:d", Kind: "stop"}
	held := &opdMarker{ID: "src:x:1", Kind: "stop", twin: step("fn:e")}
	plan := []*opdMarker{hand, stop, step("fn:a"), step("fn:b"), step("fn:d"), step("fn:e"), {ID: "fn:r", Kind: "trace", Group: "recipe:x"}}
	got := opdMissing(plan, []*opdMarker{step("fn:a"), hand, stop, held})
	if len(got) != 1 || got[0].ID != "fn:b" || stop.twin == nil || stop.twin.ID != "fn:d" {
		t.Errorf("%v, the stop reads %v", got, stop.twin)
	}
}

// The PS operator looks for the marks of a crash in every pass: that they are not there is no failure.
func TestOpdTraceLooked(t *testing.T) {
	cat := opdCall{Group: "exec", Verb: "Run", Name: "odps-mysql-0", Text: "cat /var/lib/mysql/full-cluster-crash", Err: "command terminated with exit code 1"}
	bad := opdCall{Group: "exec", Verb: "Run", Name: "odps-mysql-1", Text: "mysql -e 'x'", Err: "command terminated with exit code 1"}
	name := func(s string) string { return s }
	s := opdTraceStory(&opdPass{Calls: []opdCall{cat, cat}}, 0, name)
	if strings.Contains(s, "failed") || !strings.Contains(s, "It ran 2 commands in pods, 2 of them to look for a file that is not there.") {
		t.Error(s)
	}
	if s = opdTraceStory(&opdPass{Calls: []opdCall{cat, bad}}, 0, name); !strings.Contains(s, "The command in odps-mysql-1 failed") || strings.Contains(s, "more like it") {
		t.Error(s)
	}
}
