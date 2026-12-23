package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The captures in testdata/opdebug/snap are real: the four operators under Delve in the lab, taken
// with opdSnapRead itself, whose evaluations are kept with them. In pxc-lock, pxc-hang, ps-exec and
// psmdb-mongo one database process was stopped with SIGSTOP. Passwords are replaced by N0tReal9x.

type opdSnapFixture struct {
	At       int64             `json:"at"`
	PausedUS int64             `json:"pausedUs"`
	Names    []string          `json:"names"`
	Gs       [][]any           `json:"gs"`
	Pods     map[string]string `json:"pods"`
	Evals    []struct {
		G    int64        `json:"g"`
		F    int          `json:"f"`
		E    string       `json:"e"`
		V    *dlvVariable `json:"v"`
		Err  string       `json:"err"`
		Used bool         `json:"-"`
	} `json:"evals"`
}

func opdSnapLoad(t *testing.T, name string) *opdSnapIn {
	t.Helper()
	b, err := os.ReadFile("testdata/opdebug/snap/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var f opdSnapFixture
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&f); err != nil {
		t.Fatal(err)
	}
	n := func(v any) int64 { i, _ := v.(json.Number).Int64(); return i }
	in := &opdSnapIn{At: time.Unix(0, f.At), Paused: time.Duration(f.PausedUS) * time.Microsecond, Stacks: map[int64][]dlvStackframe{}}
	for _, g := range f.Gs {
		id := n(g[0])
		in.Goroutines = append(in.Goroutines, dlvGoroutine{ID: id, Status: uint64(n(g[1])), WaitReason: n(g[2]), WaitSince: n(g[3]),
			GoStatementLoc: dlvLocation{Function: &dlvFunction{Name: f.Names[n(g[4])]}}})
		for _, fr := range g[5].([]any) {
			x := fr.([]any)
			in.Stacks[id] = append(in.Stacks[id], dlvStackframe{dlvLocation: dlvLocation{File: f.Names[n(x[1])], Line: int(n(x[2])), Function: &dlvFunction{Name: f.Names[n(x[0])]}}})
		}
	}
	in.Eval = func(g int64, frame int, expr string) (dlvVariable, error) {
		for _, e := range f.Evals {
			if e.G == g && e.F == frame && e.E == expr {
				if e.V == nil {
					return dlvVariable{}, errors.New(e.Err)
				}
				return *e.V, nil
			}
		}
		return dlvVariable{}, fmt.Errorf("not recorded: %d %d %s", g, frame, expr)
	}
	in.Pod = func(ip string) (string, string) {
		ns, name, _ := strings.Cut(f.Pods[ip], "/")
		return ns, name
	}
	in.Target = k3dDebugTarget{HostPort: 30400, Operator: name, Deployment: "the-operator"}
	return in
}

func opdSnapTake(t *testing.T, in *opdSnapIn) *opdSnapshot {
	t.Helper()
	read := opdSnapRead(in)
	d := read.(*opdSnapData)
	if d.Evals > opdSnapMaxEval {
		t.Fatalf("%d evaluations", d.Evals)
	}
	s := opdSnapBuild(in, read)
	n := 0
	for _, g := range s.Groups {
		sum := 0
		for _, r := range g.Rows {
			sum += r.Count
			if r.Count != len(r.IDs) {
				t.Errorf("%s: count %d, %d ids", r.Name, r.Count, len(r.IDs))
			}
		}
		if sum != g.Total {
			t.Errorf("%s: rows hold %d of %d", g.Purpose, sum, g.Total)
		}
		n += sum
	}
	if n != s.Total || n != len(in.Goroutines) {
		t.Errorf("groups hold %d of %d goroutines", n, s.Total)
	}
	return s
}

func opdSnapRowOf(t *testing.T, s *opdSnapshot, name string) opdGo {
	t.Helper()
	for _, g := range s.Groups {
		for _, r := range g.Rows {
			if r.Name == name {
				return r
			}
		}
	}
	t.Fatalf("no row %q", name)
	return opdGo{}
}

func opdSnapNextOf(s *opdSnapshot, id string) opdNext {
	for _, n := range s.Next {
		if n.ID == id {
			return n
		}
	}
	return opdNext{}
}

func TestOpdSnapVerdicts(t *testing.T) {
	for _, c := range []struct{ name, tone, verdict string }{
		{"pxc-lock", "warn", "The pxc worker has waited 7.3 s for the first word of MySQL on odpxc-pxc-0 (10.42.0.12:33062) on a new connection, 41 s into its pass over odpxc. " +
			"It is in reconcileReplication, queries.New. It holds the lock for odpxc (statusMutex), so the version check queues behind it, for 1.7 s so far. " +
			"It gives up by itself in 7.7 s. Nothing else in the operator waits for anything unusual."},
		{"pxc-hang", "ok", "Nothing is stuck. The pxc worker is 0.3 s into its pass over odpxc and waits for the first word of MySQL on odpxc-pxc-0 (10.42.0.12:3306) on a new connection. " +
			"The version check waits for the lock for odpxc (statusMutex), held by the pxc worker."},
		{"pxc-idle", "ok", "Nothing is stuck: the workers are idle, waiting for the next change."},
		{"pxc-busy", "ok", "Nothing is stuck. The pxc worker is working on odpxc, 16 ms into its pass."},
		{"ps-exec", "warn", "The ps worker is 7 s into its pass over odps and waits for a command to finish in odps-mysql-0, container mysql. The command is mysql --database performance_schema -p*** "},
		{"ps-busy", "ok", "Nothing is stuck. The ps worker is 0.2 s into its pass over odps and waits for an answer from check.percona.com."},
		{"psmdb-mongo", "ok", "Nothing is stuck. The psmdb worker is 3.5 s into its pass over odpsmdb and waits for a MongoDB member that can take the command; odpsmdb-rs0-0 (10.42.0.11:27017) has not answered yet."},
		{"pg-idle", "ok", "Nothing is stuck: the workers are idle, waiting for the next change."},
	} {
		s := opdSnapTake(t, opdSnapLoad(t, c.name))
		if !strings.HasPrefix(s.Verdict, c.verdict) || s.Tone != c.tone {
			t.Errorf("%s: %s\n got %s\nwant %s", c.name, s.Tone, s.Verdict, c.verdict)
		}
		b, _ := json.Marshal(s)
		if strings.Contains(string(b), "N0tReal9x") {
			t.Errorf("%s shows a password", c.name)
		}
	}
}

func TestOpdSnapLockChain(t *testing.T) {
	s := opdSnapTake(t, opdSnapLoad(t, "pxc-lock"))
	w, v := opdSnapRowOf(t, s, "pxc worker"), opdSnapRowOf(t, s, "version check")
	if w.Object != "default/odpxc" || w.Wait.Kind != "io" || w.Wait.Pod != "default/odpxc-pxc-0" || w.SinceHow != "" || w.Wait.Until == 0 || w.PassMs < 40000 {
		t.Errorf("worker: %+v", w)
	}
	if v.Purpose != "cron" || v.Object != "default/odpxc" || v.Wait.Holder != w.ID || v.Wait.Lock != "lock for odpxc (statusMutex)" || v.SinceMs != 1703 {
		t.Errorf("version check: %+v", v)
	}
	if len(s.Edges) != 2 || s.Edges[1].To != fmt.Sprintf("g:%d", w.ID) || s.Edges[0].To != "peer:10.42.0.12:33062" {
		t.Errorf("edges: %+v", s.Edges)
	}
	if n := opdSnapNextOf(s, "packets"); n.Arg != "default/odpxc-pxc-0" {
		t.Errorf("packets: %+v", n)
	}
	if n := opdSnapNextOf(s, "stop-on-return"); n.Arg != "queries.New" || n.G != w.ID {
		t.Errorf("stop: %+v", n)
	}
}

// The same goroutine at the same line is stuck, one that began to wait after the last snapshot is not.
func TestOpdSnapCompare(t *testing.T) {
	prev := opdSnapTake(t, opdSnapLoad(t, "pxc-lock"))
	prev.At -= 3000
	in := opdSnapLoad(t, "pxc-lock")
	in.Prev = prev
	s := opdSnapTake(t, in)
	if s.Than != prev.ID || !opdSnapRowOf(t, s, "pxc worker").Stuck || opdSnapRowOf(t, s, "version check").Stuck {
		t.Error("stuck marks are wrong")
	}
	if !strings.Contains(s.Verdict, "It waited at the same line in the snapshot 3 s before.") {
		t.Error(s.Verdict)
	}
	in = opdSnapLoad(t, "ps-exec")
	prev = opdSnapTake(t, in)
	prev.At -= 5000
	in.Prev = prev
	if r := opdSnapRowOf(t, opdSnapTake(t, in), "ps worker"); !r.Stuck || r.SinceHow != "least" || r.SinceMs != 5000 {
		t.Errorf("exec: %v %d %s", r.Stuck, r.SinceMs, r.SinceHow)
	}
	for i := range prev.Groups { // another pass, the same line: traffic
		for j := range prev.Groups[i].Rows {
			prev.Groups[i].Rows[j].PassStart -= 60000
		}
	}
	if opdSnapRowOf(t, opdSnapTake(t, in), "ps worker").Stuck {
		t.Error("another pass counts as stuck")
	}
}

// Without values the frames alone still tell what is what, and a slow debugger cannot hold the
// operator longer than the budget.
func TestOpdSnapNoValues(t *testing.T) {
	in := opdSnapLoad(t, "pxc-lock")
	in.Eval = nil
	s := opdSnapTake(t, in)
	if r := opdSnapRowOf(t, s, "pxc worker"); r.Wait.Text != "the first word of MySQL on a new connection" {
		t.Error(r.Wait.Text)
	}
	if s = opdSnapBuild(in, nil); s.Verdict == "" {
		t.Error("no verdict")
	}
	in = opdSnapLoad(t, "pxc-lock")
	in.Eval = func(int64, int, string) (dlvVariable, error) {
		time.Sleep(20 * time.Millisecond)
		return dlvVariable{}, errors.New("no")
	}
	t0 := time.Now()
	opdSnapRead(in)
	if d := time.Since(t0); d > opdSnapBudget+100*time.Millisecond {
		t.Errorf("took %s", d)
	}
	if s = opdSnapBuild(&opdSnapIn{At: time.Now()}, nil); s.Tone != "warn" {
		t.Error(s.Verdict)
	}
}

func TestOpdSnapRemembersClock(t *testing.T) {
	in := opdSnapLoad(t, "pxc-idle")
	in.Target.Label = t.Name()
	opdSnapRead(in)
	rec, asked := in.Eval, 0
	in.Eval = func(g int64, f int, e string) (dlvVariable, error) {
		if strings.HasPrefix(e, "*(*uint64)(") {
			asked++
			v, _ := rec(g, f, "runtime.memstats.last_gc_unix")
			if m, _ := rec(g, f, "runtime.memstats.last_gc_nanotime"); e == fmt.Sprintf("*(*uint64)(%#x)", m.Addr) {
				v = m
			}
			return v, nil
		}
		if strings.HasPrefix(e, "runtime.") {
			t.Errorf("asked for %s again", e)
		}
		return rec(g, f, e)
	}
	if d := opdSnapRead(in).(*opdSnapData); asked != 2 || d.Now == 0 {
		t.Errorf("asked %d times, now %d", asked, d.Now)
	}
}

// ---------------------------------------------------------------- hand-made stacks, with the names real ones have

func opdSnapHand(id int64, reason int64, frames ...string) (dlvGoroutine, []dlvStackframe) {
	var st []dlvStackframe
	for i, f := range frames {
		file := "/usr/local/go/src/x.go"
		if strings.Contains(f, "percona-") {
			file = "/go/src/github.com/percona/x.go"
		} else if strings.Contains(f, ".io/") || strings.Contains(f, "github.com") {
			file = "/go/pkg/mod/x.go"
		}
		st = append(st, dlvStackframe{dlvLocation: dlvLocation{File: file, Line: 10 + i, Function: &dlvFunction{Name: f}}})
	}
	return dlvGoroutine{ID: id, Status: 4, WaitReason: reason}, st
}

var opdSnapHandWorker = []string{"github.com/percona/percona-x-operator/pkg/x.(*R).Reconcile",
	"sigs.k8s.io/controller-runtime/pkg/internal/controller.(*Controller[go.shape.struct { k8s.io/a/b.C }]).reconcileHandler",
	"sigs.k8s.io/controller-runtime/pkg/internal/controller.(*Controller[go.shape.struct { k8s.io/a/b.C }]).processNextWorkItem"}

func TestOpdSnapKindsOfWait(t *testing.T) {
	str := func(s string) dlvVariable { return dlvVariable{Kind: 24, Value: s, Len: int64(len(s))} }
	num := func(s string) dlvVariable { return dlvVariable{Kind: 2, Value: s} }
	for _, c := range []struct {
		frames     []string
		vals       map[string]dlvVariable
		kind, text string
	}{
		{[]string{"runtime.gopark", "time.Sleep", "github.com/percona/percona-x-operator/pkg/x.(*R).waitPod"},
			map[string]dlvVariable{"ns": num("time.Second (1000000000)")}, "sleep", "a pause of 1 s to end"},
		{[]string{"runtime.gopark", "runtime.selectgo", "net.(*Resolver).lookupIPAddr", "net.(*Dialer).DialContext"},
			map[string]dlvVariable{"host": str("check.percona.com")}, "io", "the address of check.percona.com (DNS)"},
		{[]string{"runtime.gopark", "runtime.netpollblock", "internal/poll.runtime_pollWait", "internal/poll.(*pollDesc).wait", "net.(*netFD).connect", "net.(*Dialer).DialContext", "github.com/go-sql-driver/mysql.(*connector).Connect"},
			map[string]dlvVariable{"address": str("c1-pxc-1.c1-pxc.prod:3306")}, "io", "a connection to MySQL on c1-pxc-1 (c1-pxc-1.c1-pxc.prod:3306) to open"},
		{[]string{"runtime.gopark", "runtime.selectgo", "net/http.(*http2ClientConn).roundTrip", "net/http.(*Client).do", "k8s.io/client-go/rest.(*Request).request"},
			map[string]dlvVariable{"req.Method": str("GET"), "req.URL.Path": str("/api/v1/pods"), "req.URL.Host": str("10.43.0.1:443")}, "io", "an answer from the Kubernetes API server"},
		{[]string{"runtime.gopark", "runtime.selectgo", "k8s.io/client-go/tools/remotecommand.(*spdyStreamExecutor).StreamWithContext", "github.com/percona/percona-postgresql-operator/v3/internal/controller/runtime.(*R).X.NewPodExecutor.func2"},
			map[string]dlvVariable{"namespace": str("prod"), "pod": str("pg-0"), "container": str("database")}, "exec", "a command to finish in pg-0, container database"},
		{[]string{"runtime.gopark", "runtime.selectgo", "golang.org/x/time/rate.(*Limiter).WaitN", "k8s.io/client-go/rest.(*Request).tryThrottleWithInfo"}, nil, "sleep", "its turn: the operator limits its own requests to the API server"},
		{[]string{"runtime.gopark", "runtime.selectgo", "github.com/percona/percona-x-operator/pkg/x.retry", "github.com/percona/percona-x-operator/pkg/x.(*R).waitPodRestart"}, nil, "sleep", "the next try of a check it repeats"},
		{[]string{"runtime.gopark", "runtime.selectgo", "github.com/percona/percona-x-operator/pkg/x.(*R).fetch"}, nil, "select", "one of several things (select)"},
		{[]string{"runtime.gopark", "runtime.semacquire1", "sync.runtime_SemacquireWaitGroup", "sync.(*WaitGroup).Wait"}, nil, "cond", "goroutines it started to finish"},
		{[]string{"runtime.gopark", "runtime.chanrecv", "runtime.chanrecv1"}, nil, "chan", "another goroutine (a channel)"},
	} {
		g, st := opdSnapHand(7, 0, append(append([]string{}, c.frames...), opdSnapHandWorker...)...)
		in := &opdSnapIn{At: time.Now(), Goroutines: []dlvGoroutine{g}, Stacks: map[int64][]dlvStackframe{7: st}}
		in.Target.Namespace = "prod"
		in.Eval = func(_ int64, _ int, e string) (dlvVariable, error) {
			if v, ok := c.vals[e]; ok {
				return v, nil
			}
			return dlvVariable{}, errors.New("no")
		}
		if r := opdSnapRowOf(t, opdSnapTake(t, in), "x worker"); r.Wait.Kind != c.kind || r.Wait.Text != c.text {
			t.Errorf("got %s %q, want %s %q", r.Wait.Kind, r.Wait.Text, c.kind, c.text)
		}
	}
}

// A pass that polls is long though each of its pauses is short.
func TestOpdSnapPolls(t *testing.T) {
	g, st := opdSnapHand(1, 0, append([]string{"runtime.gopark", "runtime.selectgo", "github.com/percona/percona-x-operator/pkg/x.retry", "github.com/percona/percona-x-operator/pkg/x.(*R).waitPodRestart",
		"github.com/percona/percona-x-operator/pkg/x.(*R).smartUpdate"}, opdSnapHandWorker...)...)
	for _, c := range []struct {
		pass          time.Duration
		tone, verdict string
	}{
		{75 * time.Second, "warn", "The x worker is 75 s into its pass over od: it repeats a check until that comes out right, and pauses between the tries. It is in smartUpdate, waitPodRestart. "},
		{3 * time.Second, "ok", "Nothing is stuck. "},
	} {
		in := &opdSnapIn{At: time.Now(), Goroutines: []dlvGoroutine{g}, Stacks: map[int64][]dlvStackframe{1: st}}
		r := opdSnapRead(in).(*opdSnapData)
		f := r.fact(1)
		f.Object, f.PassWall = "prod/od", in.At.Add(-c.pass).UnixNano()
		if s := opdSnapBuild(in, r); s.Tone != c.tone || !strings.HasPrefix(s.Verdict, c.verdict) {
			t.Errorf("%s: %s %s", c.pass, s.Tone, s.Verdict)
		}
	}
}

func TestOpdSnapDeadlock(t *testing.T) {
	lock := []string{"runtime.gopark", "runtime.semacquire1", "sync.(*Mutex).lockSlow", "sync.(*Mutex).Lock"}
	g1, s1 := opdSnapHand(1, 0, append(append([]string{}, lock...), opdSnapHandWorker...)...)
	g2, s2 := opdSnapHand(2, 0, append(append([]string{}, lock...), "github.com/percona/percona-x-operator/pkg/x.(*R).scheduleEnsureVersion.func1", "github.com/robfig/cron/v3.(*Cron).startJob.func1")...)
	in := &opdSnapIn{At: time.Now(), Goroutines: []dlvGoroutine{g1, g2}, Stacks: map[int64][]dlvStackframe{1: s1, 2: s2}}
	r := opdSnapRead(in).(*opdSnapData)
	r.Now = 100e9
	r.fact(1).Holder, r.fact(2).Holder = 2, 1
	r.fact(1).Since, r.fact(2).Since = 40e9, 41e9
	s := opdSnapBuild(in, r)
	if s.Tone != "danger" || !strings.HasPrefix(s.Verdict, "A deadlock: the x worker and the version check each wait") {
		t.Error(s.Tone, s.Verdict)
	}
}

// Go renumbered its wait reasons twice: a goroutine whose frames say nothing is read by the table
// the others agree with.
func TestOpdSnapReasonTables(t *testing.T) {
	for _, c := range []struct {
		sel, mu int64
		want    string
	}{{18, 22, "mutex"}, {9, 21, "mutex"}, {9, 24, "cond"}} {
		g, st := opdSnapHand(1, c.sel, "runtime.gopark", "runtime.selectgo", "github.com/x.y")
		sl, ss := opdSnapHand(3, map[int64]int64{22: 14, 21: 19, 24: 19}[c.mu], "runtime.gopark", "time.Sleep")
		o, so := opdSnapHand(2, c.mu, "github.com/x.z")
		gs := opdSnapStacks(&opdSnapIn{Goroutines: []dlvGoroutine{g, sl, o}, Stacks: map[int64][]dlvStackframe{1: st, 2: so, 3: ss}})
		if gs[2].Kind != c.want {
			t.Errorf("%d: %s, want %s", c.mu, gs[2].Kind, c.want)
		}
	}
}

func TestOpdSnapWords(t *testing.T) {
	for in, want := range map[string]string{
		"a/b.(*C[go.shape.struct { x.io/y.Z }]).Start.func2.2": "Start",
		"a/pxc.(*R).Reconcile.func1":                           "Reconcile",
		"a/x.(*T).Read-fm":                                     "Read",
	} {
		if got := opdSnapFunc(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	if got := opdSnapWords("reconcilePVCs"); got != "reconcile PVCs" && got != "reconcile PV cs" {
		t.Error(got)
	}
	for d, want := range map[time.Duration]string{400 * time.Millisecond: "0.4 s", 41 * time.Second: "41 s", 5 * time.Second: "5 s", 9960 * time.Millisecond: "10 s", 3 * time.Minute: "3 min", 40 * time.Hour: "40 h", 72 * time.Hour: "3 days"} {
		if got := opdSnapDur(d); got != want {
			t.Errorf("%s: %s", d, got)
		}
	}
	for in, hidden := range map[string]string{"mysqlsh --uri operator:s3cr3tpw@odps-mysql-2.x": "s3cr3tpw", "mysql -ps3cr3tpw -u root": "s3cr3tpw"} {
		if got := opdSnapMask(in); strings.Contains(got, hidden) {
			t.Error(got)
		}
	}
	if w, m := opdSnapTime(dlvVariable{Children: []dlvVariable{{Name: "wall", Value: "14034048412381959419"}, {Name: "ext", Value: "2115202158468"}}}); m != 2115202158468 || time.Unix(0, w).UTC().Format(time.RFC3339) != "2026-12-23T05:25:07Z" {
		t.Error(w, m)
	}
}

// A pass that a debugger held for 28 of its 31 seconds ran for three.
func TestOpdSnapHalted(t *testing.T) {
	at := time.UnixMilli(100_000)
	halts := []opdSpan{{10_000, 20_000}, {70_000, 90_000}, {91_000, 99_000}}
	for _, c := range []struct{ d, want time.Duration }{{31 * time.Second, 28 * time.Second}, {5 * time.Second, 4 * time.Second}, {time.Second, 0}, {95 * time.Second, 38 * time.Second}} {
		if got := opdHalted(halts, at, c.d); got != c.want {
			t.Errorf("%s: %s, want %s", c.d, got, c.want)
		}
	}
}
