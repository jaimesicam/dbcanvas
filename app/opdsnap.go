package main

import (
	"regexp"
	"strings"
	"time"
)

// opdsnap.go: a snapshot of the operator, for "it is not doing anything". What every goroutine is for
// and what it waits for is decided here from the names on its stack. opdsnapread.go reads the few
// values that need the operator paused, opdsnapbuild.go puts the page together afterwards.
//
// Names come first and Go's wait reason second: the reason is a bare number whose meaning moves
// between Go releases, and "select" says nothing where the frame above it says "an exec stream".

type opdSnapIn struct {
	At         time.Time // when the operator was halted
	Paused     time.Duration
	Goroutines []dlvGoroutine
	Stacks     map[int64][]dlvStackframe
	// Eval reads a value in a frame of a goroutine; only set while the snapshot is taken. It should
	// follow pointers two levels deep and load strings of 300 characters and arrays of 64.
	Eval   func(g int64, frame int, expr string) (dlvVariable, error)
	Source func(compiled string) (file string, own bool)
	// Pod names an address. A Service comes back as "svc/<name>".
	Pod    func(ip string) (ns, name string)
	Prev   *opdSnapshot
	Target k3dDebugTarget
	// Halts are when a debugger had the operator stopped: nothing waited for anybody else then.
	Halts []opdSpan
}

// opdSpan is a stretch of time in unix ms.
type opdSpan struct{ From, To int64 }

// opdHalted is how much of the last d before at was spent stopped by a debugger.
func opdHalted(halts []opdSpan, at time.Time, d time.Duration) (sum time.Duration) {
	to := at.UnixMilli()
	from := to - d.Milliseconds()
	for _, h := range halts {
		if a, b := max(h.From, from), min(h.To, to); b > a {
			sum += time.Duration(b-a) * time.Millisecond
		}
	}
	return min(sum, d)
}

// ---------------------------------------------------------------- names

// opdSnapBare is a function's name without type arguments, which hold slashes and dots of their own.
func opdSnapBare(fn string) string {
	if !strings.Contains(fn, "[") {
		return fn
	}
	var b strings.Builder
	depth := 0
	for _, r := range fn {
		switch {
		case r == '[':
			depth++
		case r == ']' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// opdSnapSpec is the name as Delve takes it: the package's last word, the receiver, the function.
func opdSnapSpec(fn string) string {
	fn = opdSnapBare(fn)
	return fn[strings.LastIndexByte(fn, '/')+1:]
}

var opdSnapClosure = regexp.MustCompile(`(\.(func|gowrap|deferwrap)?\d+(\.\d+)*|-fm|-range\d+)+$`)

// opdSnapFunc is the plain function name: closures count as the function they are written in.
func opdSnapFunc(fn string) string {
	s := opdSnapClosure.ReplaceAllString(opdSnapSpec(fn), "")
	return s[strings.LastIndexByte(s, '.')+1:]
}

func opdSnapIsRuntime(fn string) bool {
	return strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "internal/runtime/")
}

// ---------------------------------------------------------------- Go's wait reasons

// opdSnapReasons are the numbers of runtime/runtime2.go that say something, per Go release.
var opdSnapReasons = []struct {
	Go    string
	Kinds map[int64]string
}{
	{"1.26", map[int64]string{1: "gc", 2: "io", 4: "gc", 5: "gc", 7: "gc", 8: "gc", 9: "gc", 10: "gc", 11: "gc", 12: "gc", 13: "mutex", 14: "sleep", 15: "chan", 16: "chan", 17: "select", 18: "select", 19: "chan", 20: "chan", 21: "cond", 22: "mutex", 23: "mutex", 24: "mutex", 25: "cond", 27: "gc", 28: "gc", 29: "gc", 46: "gc"}},
	{"1.25", map[int64]string{1: "gc", 2: "io", 3: "chan", 4: "chan", 6: "gc", 7: "gc", 9: "select", 10: "select", 11: "gc", 12: "gc", 13: "gc", 14: "chan", 15: "chan", 16: "gc", 17: "gc", 18: "gc", 19: "mutex", 20: "sleep", 21: "cond", 22: "mutex", 23: "mutex", 24: "mutex", 25: "cond", 27: "gc", 28: "gc", 29: "gc", 46: "gc"}},
	{"1.24", map[int64]string{1: "gc", 2: "io", 3: "chan", 4: "chan", 6: "gc", 7: "gc", 9: "select", 10: "select", 11: "gc", 12: "gc", 13: "gc", 14: "chan", 15: "chan", 16: "gc", 17: "gc", 18: "mutex", 19: "sleep", 20: "cond", 21: "mutex", 22: "mutex", 23: "mutex", 24: "cond", 26: "gc", 27: "gc", 28: "gc"}},
	{"1.21", map[int64]string{1: "gc", 2: "io", 3: "chan", 4: "chan", 6: "gc", 7: "gc", 9: "select", 10: "select", 11: "gc", 12: "gc", 13: "gc", 14: "chan", 15: "chan", 16: "gc", 17: "gc", 18: "mutex", 19: "sleep", 20: "cond", 21: "mutex", 22: "mutex", 23: "mutex", 25: "gc", 26: "gc", 27: "gc"}},
}

// opdSnapFrameKind is what the runtime frames on top of a stack say the goroutine does. "" when they
// say nothing.
func opdSnapFrameKind(bare []string) string {
	for _, fn := range bare {
		switch fn {
		case "time.Sleep", "runtime.timeSleep":
			return "sleep"
		case "sync.(*Mutex).Lock", "internal/sync.(*Mutex).Lock", "sync.(*RWMutex).Lock", "sync.(*RWMutex).RLock":
			return "mutex"
		case "runtime.netpollblock", "internal/poll.runtime_pollWait", "internal/poll.(*pollDesc).wait":
			return "io"
		case "runtime.selectgo", "runtime.block":
			return "select"
		case "runtime.chanrecv", "runtime.chansend":
			return "chan"
		case "sync.runtime_notifyListWait", "sync.(*WaitGroup).Wait":
			return "cond"
		case "runtime.gcBgMarkWorker", "runtime.bgsweep", "runtime.bgscavenge", "runtime.forcegchelper",
			"runtime.runFinalizers", "runtime.runfinq", "runtime.runCleanups", "runtime.updateMaxProcsGoroutine":
			return "gc"
		case "runtime.notetsleepg":
			return "syscall"
		}
		if !opdSnapIsRuntime(fn) && !strings.HasPrefix(fn, "sync.") && !strings.HasPrefix(fn, "internal/") && !strings.HasPrefix(fn, "syscall.") {
			return ""
		}
	}
	return ""
}

// opdSnapGoTable picks the table of wait reasons that agrees best with the goroutines whose frames
// already say what they do, so the operator's Go version need not be known.
func opdSnapGoTable(gs []*opdSnapG) map[int64]string {
	best, score := opdSnapReasons[0].Kinds, -1
	for _, t := range opdSnapReasons {
		n := 0
		for _, g := range gs {
			if g.frameKind != "" && g.Status == 4 && t.Kinds[g.WaitReason] == g.frameKind {
				n++
			}
		}
		if n > score {
			best, score = t.Kinds, n
		}
	}
	return best
}

// ---------------------------------------------------------------- one goroutine

// opdSnapG is a goroutine with what its stack says.
type opdSnapG struct {
	dlvGoroutine
	Stack []dlvStackframe
	Bare  []string // function names without type arguments, one per frame
	Own   []bool   // the operator's code
	Files []string

	Purpose, Name string
	Idle          bool   // where a goroutine of this purpose belongs when there is nothing to do
	IdleText      string // what it then waits for

	Kind      string // opdWait.Kind
	What      string // finer than Kind: exec dns dial http mongo net accept waitgroup ratelimit cachesync poll …
	At        int    // the frame that says so
	Doing     string
	frameKind string
}

// find is the first frame (from the top) whose name ends with or matches one of the names, or -1.
func (g *opdSnapG) find(names ...string) int {
	for i, fn := range g.Bare {
		for _, n := range names {
			if strings.HasSuffix(fn, n) {
				return i
			}
		}
	}
	return -1
}

func (g *opdSnapG) match(re *regexp.Regexp) int {
	for i, fn := range g.Bare {
		if re.MatchString(fn) {
			return i
		}
	}
	return -1
}

func (g *opdSnapG) has(sub string) bool {
	for _, fn := range g.Bare {
		if strings.Contains(fn, sub) {
			return true
		}
	}
	return false
}

// ownTop and ownBottom are the operator's innermost and outermost frame, or -1.
func (g *opdSnapG) ownTop() int {
	for i, own := range g.Own {
		if own && !opdSnapExecRe.MatchString(g.Bare[i]) && !strings.HasPrefix(g.Bare[i], "main.main") {
			return i
		}
	}
	return -1
}

func (g *opdSnapG) ownBottom() int {
	for i := len(g.Own) - 1; i >= 0; i-- {
		// gowrap is the compiler's, named after the function that said go.
		if g.Own[i] && !strings.HasPrefix(g.Bare[i], "main.main") && (i == 0 || !strings.Contains(g.Bare[i], ".gowrap")) {
			return i
		}
	}
	return -1
}

func opdSnapOwnFile(file string) bool {
	return strings.HasSuffix(file, ".go") && !strings.Contains(file, "/pkg/mod/") && !strings.Contains(file, "/usr/local/go")
}

const (
	opdSnapHandler = "internal/controller.(*Controller).reconcileHandler"
	opdSnapNext    = "internal/controller.(*Controller).processNextWorkItem"
)

var (
	// The operators' own exec helpers: every one takes pod, container and command under these names.
	opdSnapExecRe  = regexp.MustCompile(`clientcmd\.\(\*[cC]lient\)\.Exec$|\.NewPodExecutor\.func\d+$`)
	opdSnapStream  = regexp.MustCompile(`remotecommand\..*\.(StreamWithContext|Stream)$`)
	opdSnapRound   = regexp.MustCompile(`http2.*ClientConn\)\.[rR]oundTrip$|net/http\.\(\*persistConn\)\.roundTrip$`)
	opdSnapReadLp  = regexp.MustCompile(`http2.*ClientConn\)\.readLoop$|net/http\.\(\*persistConn\)\.readLoop$`)
	opdSnapSelSrv  = regexp.MustCompile(`topology\.\(\*Topology\)\.SelectServer$`)
	opdSnapPool    = regexp.MustCompile(`topology\.\(\*pool\)\.checkOut$|pgxpool\.\(\*Pool\)\.Acquire$`)
	opdSnapDialRe  = regexp.MustCompile(`^net\.\(\*Dialer\)\.DialContext$`)
	opdSnapHTTPDo  = regexp.MustCompile(`^net/http\.\(\*Client\)\.do$`)
	opdSnapLimitRe = regexp.MustCompile(`tryThrottle|flowcontrol\.\(\*tokenBucketRateLimiter\)\.Wait$|x/time/rate\.\(\*Limiter\)\.Wait`)
	opdSnapSyncRe  = regexp.MustCompile(`(WaitForCacheSync|WaitForNamedCacheSync\w*)$`)
	opdSnapPollRe  = regexp.MustCompile(`apimachinery/pkg/util/wait\.(Poll\w*|ExponentialBackoff\w*|loopConditionUntilContext)$`)
	opdSnapRetryRe = regexp.MustCompile(`^(?i:retry\w*|wait\w*|poll\w*)$|AndWait$`)
	opdSnapSQLRe   = regexp.MustCompile(`^database/sql\.\(\*(DB|Tx|Conn|Stmt)\)\.(QueryContext|ExecContext|PingContext|PrepareContext|BeginTx)$`)
)

// opdSnapStacks reads every goroutine's stack into names, purpose and kind of wait.
func opdSnapStacks(in *opdSnapIn) []*opdSnapG {
	out := make([]*opdSnapG, 0, len(in.Goroutines))
	names := map[string]string{}
	type src struct {
		file string
		own  bool
	}
	files := map[string]src{}
	for _, raw := range in.Goroutines {
		g := &opdSnapG{dlvGoroutine: raw, Stack: in.Stacks[raw.ID], At: -1}
		for _, f := range g.Stack {
			fn := f.fn()
			b, ok := names[fn]
			if !ok {
				b = opdSnapBare(fn)
				names[fn] = b
			}
			s, ok := files[f.File]
			if !ok {
				if in.Source != nil {
					s.file, s.own = in.Source(f.File)
				} else {
					s.file, s.own = f.File, opdSnapOwnFile(f.File)
				}
				files[f.File] = s
			}
			g.Bare, g.Own, g.Files = append(g.Bare, b), append(g.Own, s.own), append(g.Files, s.file)
		}
		g.frameKind = opdSnapFrameKind(g.Bare)
		out = append(out, g)
	}
	table := opdSnapGoTable(out)
	for _, g := range out {
		g.wait(table)
		g.purpose()
	}
	return out
}

// wait decides what the goroutine does: Kind, What and the frame that says so.
func (g *opdSnapG) wait(table map[int64]string) {
	set := func(kind, what string, at int) { g.Kind, g.What, g.At = kind, what, at }
	switch g.Status {
	case 1, 2: // runnable, running
		set("running", "", 0)
		return
	case 3:
		set("syscall", "", 0)
		return
	case 6, 11: // dead, waiting to be used again
		set("idle", "dead", 0)
		return
	}
	kind := g.frameKind
	if kind == "" {
		kind = table[g.WaitReason]
	}
	if kind == "" {
		kind = "running" // stopped to let the collector or a signal in
		if g.WaitReason != 0 {
			kind = "gc"
		}
	}
	set(kind, "", 0)
	switch kind {
	case "gc", "running":
		return
	case "mutex":
		if i := g.find("sync.(*RWMutex).RLock", "sync.(*RWMutex).Lock"); i >= 0 {
			set(kind, "rwmutex", i)
			return
		}
		// sync.(*Mutex).Lock stands on internal/sync.(*Mutex).Lock: the outer one is meant.
		for i, fn := range g.Bare {
			if fn == "sync.(*Mutex).Lock" || (fn == "internal/sync.(*Mutex).Lock" && g.At == 0) {
				set(kind, "mutex", i)
			}
		}
		return
	}
	if i := g.match(opdSnapExecRe); i >= 0 {
		set("exec", "exec", i)
		return
	}
	if i := g.match(opdSnapStream); i >= 0 {
		set("exec", "stream", i)
		return
	}
	if kind == "sleep" {
		set(kind, "sleep", max(g.find("time.Sleep"), 0))
		return
	}
	if i := g.find("net.(*Resolver).lookupIPAddr"); i >= 0 {
		set("io", "dns", i)
		return
	}
	// net.(*netFD).Read under DialContext is a DNS question, connect is the dial itself.
	if i := g.match(opdSnapDialRe); i >= 0 {
		set("io", "dial", i)
		return
	}
	for _, c := range []struct {
		re         *regexp.Regexp
		kind, what string
	}{
		{opdSnapSelSrv, "io", "mongo"}, {opdSnapPool, "io", "pool"}, {opdSnapRound, "io", "http"},
		{opdSnapLimitRe, "sleep", "ratelimit"}, {opdSnapSyncRe, "io", "cachesync"},
	} {
		if i := g.match(c.re); i >= 0 {
			set(c.kind, c.what, i)
			return
		}
	}
	if kind == "io" {
		if i := g.find("net.(*netFD).accept"); i >= 0 {
			set("idle", "accept", i)
		} else if i := g.find("net.(*netFD).Read", "net.(*netFD).Write", "net.(*netFD).connect"); i >= 0 {
			set("io", "net", i)
		}
		return
	}
	if i := g.find("sync.(*WaitGroup).Wait"); i >= 0 {
		set("cond", "waitgroup", i)
		return
	}
	if i := g.match(opdSnapPollRe); i >= 0 && (kind == "select" || kind == "chan") {
		set("sleep", "poll", i)
		return
	}
	// The operators' own helpers of that kind: PXC's retry and waitFor… stand on their ticker's select.
	if top := g.ownTop(); top > 0 && kind == "select" && opdSnapIsRuntime(g.Bare[top-1]) && opdSnapRetryRe.MatchString(opdSnapFunc(g.Bare[top])) {
		set("sleep", "poll", top)
	}
}

// ---------------------------------------------------------------- purpose

type opdSnapRule struct {
	Has     string // part of a function's name anywhere on the stack
	Purpose string
	Name    string
	For     string // what it waits for when idle
}

// opdSnapRules name the goroutines of controller-runtime, client-go and the database drivers. The
// first that fits wins. Everything here sits idle between two pieces of work.
var opdSnapRules = []opdSnapRule{
	{"robfig/cron/v3.(*Cron).run", "cron", "schedule clock", "the next scheduled job"},

	{"metrics/server.(*defaultServer).Start", "server", "metrics server", "a request"},
	{"manager.(*Server).Start", "server", "health server", "a request"},
	{"webhook.(*DefaultServer).Start", "server", "webhook server", "a request"},
	{"webhook.(*hook).Start", "server", "webhook server", "a request"},
	{"certwatcher.(*CertWatcher)", "server", "webhook certificate", "a new certificate"},
	{"fsnotify.", "server", "webhook certificate", "a new certificate"},

	{"cache.(*Reflector).startResync", "runtime", "informer resync", "the next resync"},
	{"cache.(*Reflector)", "watch", "watch on the API server", "the next change in the cluster"},
	{"cache.handleAnyWatch", "watch", "watch on the API server", "the next change in the cluster"},
	{"watch.(*StreamWatcher).receive", "watch", "stream of a watch", "the next change in the cluster"},
	{"cache/internal.(*Cache).Start", "watch", "informer", "the next change in the cluster"},
	{"controller-runtime/pkg/cache.", "watch", "informer cache", "the operator to stop"},
	{"cache/internal.(*Informers)", "watch", "informer cache", "the operator to stop"},

	{"controller/priorityqueue.", "runtime", "work queue", "the next change"},
	{"util/workqueue.", "runtime", "work queue", "the next change"},
	{"internal/controller.(*Controller).Start", "runtime", "controller", "the operator to stop"},
	{"internal/controller.(*Controller).startEventSources", "runtime", "controller", "the operator to stop"},
	{"controller-runtime/pkg/source.", "runtime", "event source", "the next change"},
	{"controller-runtime/pkg/internal/syncs.", "runtime", "stop signal", "the operator to stop"},
	{"controller-runtime/pkg/manager.", "runtime", "manager", "the operator to stop"},
	{"manager/signals.", "runtime", "stop signal", "the operator to stop"},
	{"client-go/tools/cache.", "runtime", "informer plumbing", "the next change"},
	{"client-go/tools/events.", "runtime", "event recorder", "the next event to write"},
	{"client-go/tools/record.", "runtime", "event recorder", "the next event to write"},
	{"apimachinery/pkg/watch.", "runtime", "event recorder", "the next event to write"},
	{"client-go/tools/leaderelection.", "runtime", "leader election", "the next renewal"},
	{"moby/spdystream.", "runtime", "exec connection", "the next frame of the stream"},
	{"topology.", "runtime", "MongoDB driver", "the next check of the members"},
	{"go-sql-driver/mysql.", "runtime", "MySQL driver", "the end of a call"},
	{"database/sql.", "runtime", "database pool", "a connection to open"},
	{"pgxpool.", "runtime", "database pool", "a connection to open"},
	{"http2.", "runtime", "HTTP/2 stream", "the end of a request"},
	{"net/http.(*persistConn)", "runtime", "HTTP connection", "the next request"},
	{"net/http.(*http2", "runtime", "HTTP/2 stream", "the end of a request"},
	{"context.", "runtime", "context", "the end of a call"},
	{"os/signal.", "runtime", "signals", "a signal"},
}

// opdSnapJobs give the operators' scheduled functions the names the documentation uses.
var opdSnapJobs = []struct{ Has, Name string }{
	{"scheduleEnsure", "version check"}, {"EnsureVersion", "version check"}, {"TelemetryRequest", "telemetry"},
	{"scheduleTelemetry", "telemetry"}, {"createBackup", "scheduled backup"}, {"Backup", "scheduled backup"},
	{"watchCommitTimestamps", "restorable time watcher"}, {"pollAndRequeueStandbys", "standby poller"},
	{"NewTicker", "periodic trigger"}, {"webhook.(*hook).Start", "webhook setup"}, {"StopSignal", "stop signal"},
}

// opdSnapWords turns reconcileUsers into "reconcile users".
func opdSnapWords(fn string) string {
	var b strings.Builder
	r := []rune(fn)
	for i, c := range r {
		up := c >= 'A' && c <= 'Z'
		if up && i > 0 && (r[i-1] < 'A' || r[i-1] > 'Z' || (i+1 < len(r) && r[i+1] >= 'a' && r[i+1] <= 'z')) {
			b.WriteByte(' ')
		}
		if up && (i+1 == len(r) || r[i+1] < 'A' || r[i+1] > 'Z') {
			c += 'a' - 'A'
		}
		b.WriteRune(c)
	}
	return b.String()
}

func opdSnapJobName(fn string) string {
	for _, j := range opdSnapJobs {
		if strings.Contains(fn, j.Has) {
			return j.Name
		}
	}
	return opdSnapWords(opdSnapFunc(fn))
}

// opdSnapNamed is the function's name, with its package where the name alone says nothing (New, Get).
func opdSnapNamed(fn string) string {
	name := opdSnapFunc(fn)
	if len(name) < 5 {
		pkg, _, _ := strings.Cut(opdSnapSpec(fn), ".")
		return pkg + "." + name
	}
	return name
}

func (g *opdSnapG) purpose() {
	own := g.ownBottom()
	switch {
	case g.find(opdSnapHandler) >= 0:
		g.Purpose, g.Name = "worker", "worker"
		g.Doing = g.doing()
		return
	case g.find(opdSnapNext) >= 0:
		g.Purpose, g.Name, g.Idle, g.IdleText = "worker", "worker", true, "the next change"
		return
	case g.has("robfig/cron/v3.(*Cron).startJob"):
		g.Purpose, g.Name = "cron", "scheduled job"
		if own >= 0 {
			g.Name = opdSnapJobName(g.Bare[own])
		}
		g.Doing = g.doing()
		return
	case g.has("net/http.(*conn).serve"):
		g.Purpose, g.Name = "server", "request being served"
		if g.Kind == "io" && g.find("net/http.(*conn).readRequest", "bufio.(*Reader).Peek") >= 0 {
			g.Name, g.Idle, g.IdleText = "kept-open client connection", true, "the next request"
		}
		g.Doing = g.doing()
		return
	case g.match(opdSnapReadLp) >= 0:
		g.Purpose, g.Name, g.Idle, g.IdleText = "runtime", "kept-open connection", true, "the next answer"
		return
	case own >= 0:
		g.Purpose, g.Name = "other", opdSnapJobName(g.Bare[own])
		g.Doing = g.doing()
		// A loop of the operator's own that waits for its ticker or a channel is at rest.
		if top := g.ownTop(); g.Kind == "select" || g.Kind == "chan" || g.Kind == "sleep" {
			rest := top >= 0
			for i := 0; i < top; i++ {
				fn := g.Bare[i]
				rest = rest && (opdSnapIsRuntime(fn) || fn == "time.Sleep")
			}
			if rest {
				g.Idle, g.IdleText = true, "its next turn"
			}
		}
		return
	}
	for _, r := range opdSnapRules {
		if g.has(r.Has) {
			g.Purpose, g.Name, g.Idle, g.IdleText = r.Purpose, r.Name, true, r.For
			return
		}
	}
	g.Purpose, g.Name, g.Idle, g.IdleText = "runtime", "Go runtime", true, "work"
	if g.Kind == "gc" {
		g.Name, g.IdleText = "garbage collector", "the next collection"
	}
}

// doing names the step the pass is in and the function that waits: "reconcileUsers, IsOldPassDiscarded".
func (g *opdSnapG) doing() string {
	bottom, top := g.ownBottom(), g.ownTop()
	if bottom < 0 || top < 0 {
		return ""
	}
	// "retry" says nothing: what it repeats is its caller's.
	for top < bottom && g.Own[top+1] && strings.EqualFold(opdSnapFunc(g.Bare[top]), "retry") {
		top++
	}
	first, last := "", opdSnapNamed(g.Bare[top])
	entry := opdSnapFunc(g.Bare[bottom])
	for i := bottom; i >= top; i-- {
		if fn := opdSnapFunc(g.Bare[i]); g.Own[i] && fn != entry && fn != "doReconcile" && !opdSnapExecRe.MatchString(g.Bare[i]) {
			first = opdSnapNamed(g.Bare[i])
			break
		}
	}
	switch {
	case first == "":
		return entry
	case first == last:
		return first
	}
	return first + ", " + last
}
