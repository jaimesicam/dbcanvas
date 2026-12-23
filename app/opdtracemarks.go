package main

import (
	"regexp"
	"slices"
	"strings"
)

// opdtracemarks.go: the ready-made markers. A group is a set of functions every operator of the
// controller-runtime family goes through, so nobody has to know the operator's own code:
//
//	step   the controllers' Reconcile and the steps of the map; the event handlers and the queue,
//	       which say why a pass ran
//	api    the client's writes
//	reads  the client's Get and List
//	db     the lowest function that still has the statement: database/sql for PXC, the mongo driver's
//	       command, the helpers that run mysql, mysqlsh or psql in a pod for PS and PG
//	exec   the function that runs a command in a pod
//
// Markers sit at the lowest common function, not on the wrappers above it, so that a call through a
// delegating client or a retry helper is one call. Where two of them do nest (psql through exec),
// the tracer folds the inner one into the outer.

const (
	opdCtrlClient  = "sigs.k8s.io/controller-runtime/pkg/client.(*client)."
	opdCtrlSub     = "sigs.k8s.io/controller-runtime/pkg/client.(*subResourceClient)."
	opdCtrlCache   = "sigs.k8s.io/controller-runtime/pkg/cache.(*informerCache)."
	opdCtrlHandler = "sigs.k8s.io/controller-runtime/pkg/handler."
	opdCtrlQueue   = "sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue.(*priorityqueue)."
	opdWorkQueue   = "k8s.io/client-go/util/workqueue."
)

// opdTracePoint is one function the tracer knows how to read.
type opdTracePoint struct {
	Func   string // as Delve takes it, without type parameters
	Group  string // step | api | reads | db | exec | why
	Verb   string
	Kind   string   // how the arguments are read: write | patch | get | list | delete | sql | mongo | psql | mysql | mysqlsh | orc | exec | event | queue | next
	Exprs  []string // read at the entry, in the round trip of the hit itself
	After  []string // read at the returns
	Status bool     // through the status (or another) subresource
	Entry  bool     // no marker at the returns
}

var (
	opdObjExprs = []string{"obj.ObjectMeta.Namespace", "obj.ObjectMeta.Name", "obj.ObjectMeta.ResourceVersion"}
	opdRVExpr   = []string{"obj.ObjectMeta.ResourceVersion"}
	opdPodExprs = []string{"pod.ObjectMeta.Namespace", "pod.ObjectMeta.Name"}
)

// opdTraceFixed are the functions whose names are the same in every operator.
var opdTraceFixed = []opdTracePoint{
	{Func: opdCtrlClient + "Create", Group: "api", Verb: "Create", Kind: "write", Exprs: opdObjExprs, After: opdRVExpr},
	{Func: opdCtrlClient + "Update", Group: "api", Verb: "Update", Kind: "write", Exprs: opdObjExprs, After: opdRVExpr},
	{Func: opdCtrlClient + "Patch", Group: "api", Verb: "Patch", Kind: "patch", Exprs: opdObjExprs, After: opdRVExpr},
	{Func: opdCtrlClient + "Apply", Group: "api", Verb: "Patch", Kind: "apply"},
	{Func: opdCtrlClient + "Delete", Group: "api", Verb: "Delete", Kind: "delete", Exprs: opdObjExprs},
	{Func: opdCtrlClient + "DeleteAllOf", Group: "api", Verb: "Delete", Kind: "deleteall"},
	{Func: opdCtrlSub + "Create", Group: "api", Verb: "Create", Kind: "write", Exprs: opdObjExprs, Status: true},
	{Func: opdCtrlSub + "Update", Group: "api", Verb: "StatusUpdate", Kind: "write", Exprs: opdObjExprs, After: opdRVExpr, Status: true},
	{Func: opdCtrlSub + "Patch", Group: "api", Verb: "StatusPatch", Kind: "patch", Exprs: opdObjExprs, After: opdRVExpr, Status: true},
	{Func: opdCtrlSub + "Apply", Group: "api", Verb: "StatusPatch", Kind: "apply", Status: true},

	{Func: opdCtrlClient + "Get", Group: "reads", Verb: "Get", Kind: "get"},
	{Func: opdCtrlClient + "List", Group: "reads", Verb: "List", Kind: "list"},

	{Func: "database/sql.(*DB).QueryContext", Group: "db", Verb: "Query", Kind: "sql", Exprs: []string{"db.connector.cfg.Addr"}},
	{Func: "database/sql.(*DB).ExecContext", Group: "db", Verb: "Exec", Kind: "sql", Exprs: []string{"db.connector.cfg.Addr"}},
	{Func: "database/sql.(*DB).PingContext", Group: "db", Verb: "Query", Kind: "sqlping", Exprs: []string{"db.connector.cfg.Addr"}},
	{Func: "database/sql.(*Tx).QueryContext", Group: "db", Verb: "Query", Kind: "sql", Exprs: []string{"tx.db.connector.cfg.Addr"}},
	{Func: "database/sql.(*Tx).ExecContext", Group: "db", Verb: "Exec", Kind: "sql", Exprs: []string{"tx.db.connector.cfg.Addr"}},
}

// opdTraceNamed are found by their name, because the module path differs by operator and version.
var opdTraceNamed = []struct {
	re *regexp.Regexp
	p  opdTracePoint
}{
	{regexp.MustCompile(`^go\.mongodb\.org/mongo-driver/(v2/)?x/mongo/driver/operation\.\(\*Command\)\.Execute$`),
		opdTracePoint{Group: "db", Verb: "Run", Kind: "mongo"}},
	{regexp.MustCompile(`^github\.com/percona/percona-server-mysql-operator/(v\d+/)?pkg/db\.\(\*db\)\.(exec|execValues|execWithArgs)$`),
		opdTracePoint{Group: "db", Verb: "Exec", Kind: "mysql", Exprs: []string{"d.pod.ObjectMeta.Namespace", "d.pod.ObjectMeta.Name", "d.host"}}},
	{regexp.MustCompile(`^github\.com/percona/percona-server-mysql-operator/(v\d+/)?pkg/mysqlsh\.\(\*mysqlsh(Exec)?\)\.(run|runWithExec)$`),
		opdTracePoint{Group: "db", Verb: "Exec", Kind: "mysqlsh"}},
	{regexp.MustCompile(`^github\.com/percona/percona-server-mysql-operator/(v\d+/)?pkg/orchestrator\.exec$`),
		opdTracePoint{Group: "db", Verb: "Query", Kind: "orc", Exprs: opdPodExprs}},
	{regexp.MustCompile(`^github\.com/(percona|crunchydata|CrunchyData)/[a-z-]*postgres[a-z-]*/(v\d+/)?internal/postgres\.Executor\.Exec$`),
		opdTracePoint{Group: "db", Verb: "Exec", Kind: "psql"}},
	{regexp.MustCompile(`^github\.com/(percona|crunchydata|CrunchyData)/[a-z-]+/(v\d+/)?((pkg|percona)/)?clientcmd\.\(\*[cC]lient\)\.Exec$`),
		opdTracePoint{Group: "exec", Verb: "Run", Kind: "exec", Exprs: opdPodExprs}},
	{regexp.MustCompile(`^github\.com/(percona|crunchydata|CrunchyData)/[a-z-]+/(v\d+/)?internal/controller/runtime\.NewPodExecutor\.func1$`),
		opdTracePoint{Group: "exec", Verb: "Run", Kind: "exec"}},
}

// opdTraceWhy are the functions that say why an object is in the queue. They have no returns to read.
// The informers' own handler takes an "any", which Delve can not read in every Go version; the
// handlers it calls, after the predicates, have the object behind an interface of known type.
var opdTraceWhy = append(opdTraceHandlers(),
	opdTracePoint{Func: opdCtrlQueue + "AddWithOpts", Group: "why", Verb: "queue", Kind: "queue", Entry: true},
	opdTracePoint{Func: opdCtrlQueue + "GetWithPriority", Group: "why", Verb: "next", Kind: "next", Entry: true})

// Releases before controller-runtime had a priority queue.
var opdTraceOldQueue = []opdTracePoint{
	{Func: opdWorkQueue + "(*Typed).Add", Group: "why", Verb: "queue", Kind: "queue", Entry: true},
	{Func: opdWorkQueue + "(*Typed).Get", Group: "why", Verb: "next", Kind: "next", Entry: true},
	{Func: opdWorkQueue + "(*Type).Add", Group: "why", Verb: "queue", Kind: "queue", Entry: true},
	{Func: opdWorkQueue + "(*Type).Get", Group: "why", Verb: "next", Kind: "next", Entry: true},
}

func opdTraceHandlers() (out []opdTracePoint) {
	for _, h := range []string{"(*TypedEnqueueRequestForObject)", "(*EnqueueRequestForObject)", "(*enqueueRequestForOwner)", "(*enqueueRequestsFromMapFunc)", "TypedFuncs", "Funcs"} {
		arg := "evt."
		if strings.HasSuffix(h, "Funcs") {
			arg = "e."
		}
		meta := func(obj string, fields ...string) (x []string) {
			for _, f := range fields {
				x = append(x, arg+obj+".ObjectMeta."+f)
			}
			return x
		}
		f := opdCtrlHandler + h + "."
		one := meta("Object", "Namespace", "Name", "UID", "ResourceVersion")
		out = append(out,
			opdTracePoint{Func: f + "Create", Group: "why", Verb: "added", Kind: "event", Exprs: one, Entry: true},
			opdTracePoint{Func: f + "Update", Group: "why", Verb: "changed", Kind: "event", Entry: true,
				Exprs: append(meta("ObjectNew", "Namespace", "Name", "UID", "ResourceVersion", "Generation"), meta("ObjectOld", "ResourceVersion", "Generation")...)},
			opdTracePoint{Func: f + "Delete", Group: "why", Verb: "deleted", Kind: "event", Exprs: one, Entry: true})
	}
	return out
}

// opdTraceFind is one expression for all the names above: Delve walks every function of the program
// for each question, so it is asked once.
const opdTraceFind = `pkg/client\.\(\*(client|subResourceClient)\)\.(Create|Update|Patch|Apply|Delete|DeleteAllOf|Get|List)$` +
	`|pkg/cache\.\(\*informerCache\)\.(Get|List)$` +
	`|^database/sql\.\(\*(DB|Tx)\)\.(Query|Exec|Ping)Context$` +
	`|mongo/driver/operation\.\(\*Command\)\.Execute$` +
	`|-mysql-operator/.*(pkg/db\.\(\*db\)\.|pkg/mysqlsh\.\(\*mysqlsh|pkg/orchestrator\.exec$)` +
	`|internal/postgres\.Executor\.Exec$|clientcmd\.\(\*[cC]lient\)\.Exec$|NewPodExecutor\.func1$` +
	`|pkg/handler\..*\.(Create|Update|Delete)$|priorityqueue\.\(\*priorityqueue.*\)\.(AddWithOpts|GetWithPriority)$` +
	`|util/workqueue\.\(\*Type(d\[.*\])?\)\.(Add|Get)$`

// opdTracePoints picks the functions this program has. have is nil when that is not known: then the
// fixed names are tried, and Delve says which do not resolve.
func opdTracePoints(have []string) []opdTracePoint {
	if len(have) == 0 {
		return append(slices.Clone(opdTraceFixed), opdTraceWhy...)
	}
	in := map[string]bool{}
	for _, f := range have {
		in[opdTraceBare(f)] = true
	}
	var out []opdTracePoint
	take := func(ps []opdTracePoint) (n int) {
		for _, p := range ps {
			if in[p.Func] {
				out = append(out, p)
				n++
			}
		}
		return n
	}
	take(opdTraceFixed)
	if !in[opdCtrlClient+"Get"] { // a program with another client on top of the cache
		take([]opdTracePoint{{Func: opdCtrlCache + "Get", Group: "reads", Verb: "Get", Kind: "get"},
			{Func: opdCtrlCache + "List", Group: "reads", Verb: "List", Kind: "list"}})
	}
	for _, f := range have {
		for _, n := range opdTraceNamed {
			if n.re.MatchString(f) {
				p := n.p
				p.Func = f
				out = append(out, p)
			}
		}
	}
	take(opdTraceWhy)
	if !in[opdCtrlQueue+"AddWithOpts"] {
		take(opdTraceOldQueue)
	}
	return out
}

// opdTraceBare takes the type parameters out of a function's name.
func opdTraceBare(name string) string {
	if !strings.Contains(name, "[") {
		return name
	}
	var b strings.Builder
	depth := 0
	for _, r := range name {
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

// opdTraceShort is a function's name as Delve's specs and the map have it: the package's last name
// and what follows, "pxc.(*ReconcilePerconaXtraDBCluster).deploy".
func opdTraceShort(name string) string {
	name = opdTraceBare(name)
	return name[strings.LastIndexByte(name, '/')+1:]
}

// CallMarkers are the markers of one group of calls, for a stop at the next one. What is being recorded
// stays as it is.
func (t *opdPassTracer) CallMarkers(group string) []opdMarker {
	t.mu.Lock()
	groups, steps := t.groups, t.steps
	t.mu.Unlock()
	ms := t.Markers(map[string]bool{group: true}, nil)
	t.mu.Lock()
	t.groups, t.steps = groups, steps
	t.mu.Unlock()
	return slices.DeleteFunc(ms, func(m opdMarker) bool { return m.Return || m.Group != group })
}

func (t *opdPassTracer) Markers(groups map[string]bool, steps []opdStep) []opdMarker {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.groups = map[string]bool{}
	for k, v := range groups {
		t.groups[k] = v
	}
	on := func(g string) bool { return groups[g] }
	var out []opdMarker
	seen := map[string]bool{}
	add := func(m opdMarker) {
		m.Kind, m.ID = "trace", "fn:"+m.Func
		if m.Return {
			m.ID += "@return"
		}
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	both := func(m opdMarker, after []string) {
		add(m)
		m.Return, m.Exprs = true, after
		add(m)
	}
	// A pass begins and ends at Reconcile: without that nothing else can be placed in one.
	any := false
	for _, g := range []string{"step", "api", "reads", "db", "exec"} {
		any = any || on(g)
	}
	if !any {
		return nil
	}
	for _, c := range t.deps.Controllers {
		if c.Reconcile != "" {
			both(opdMarker{Func: c.Reconcile, Group: "step", Label: orDefault(c.Label, c.Name) + ": a pass"}, nil)
		}
	}
	t.learnSteps(steps)
	if on("step") {
		var walk func(steps []opdStep, depth int)
		walk = func(steps []opdStep, depth int) {
			for _, s := range steps {
				// One level down only what somebody chose: a derived outline can be dozens of small functions.
				if s.Func != "" && s.Why == "" && (depth == 0 || s.From == "curated") {
					both(opdMarker{Func: s.Func, Group: "step", Step: s.ID, Label: orDefault(s.Name, opdTraceShort(s.Func))}, nil)
				}
				walk(s.Steps, depth+1)
			}
		}
		walk(steps, 0)
	}
	if t.points == nil {
		var have []string
		if t.deps.Funcs != nil {
			have = t.deps.Funcs(opdTraceFind)
		}
		t.points = map[string]opdTracePoint{}
		for _, p := range opdTracePoints(have) {
			t.points[p.Func] = p
			t.order = append(t.order, p.Func)
		}
	}
	for _, f := range t.order {
		p := t.points[f]
		m := opdMarker{Func: p.Func, Group: p.Group, Exprs: p.Exprs, Label: opdTraceShort(p.Func)}
		switch p.Group {
		case "why":
			if on("step") {
				m.Group = "step"
				add(m)
			}
		case "exec":
			// psql and mysql run through it: the statement's pod is known here only.
			if on("exec") || on("db") {
				both(m, p.After)
			}
		default:
			if on(p.Group) {
				both(m, p.After)
			}
		}
	}
	return out
}

func (t *opdPassTracer) learnSteps(steps []opdStep) {
	t.steps = map[string]opdStep{}
	var walk func([]opdStep)
	walk = func(ss []opdStep) {
		for _, s := range ss {
			if s.Func != "" {
				if _, had := t.steps[opdTraceShort(s.Func)]; !had {
					t.steps[opdTraceShort(s.Func)] = s
				}
			}
			walk(s.Steps)
		}
	}
	walk(steps)
	t.ctls = map[string]opdController{}
	for _, c := range t.deps.Controllers {
		if c.Reconcile != "" {
			t.ctls[opdTraceShort(c.Reconcile)] = c
		}
	}
}

// opdReturnAddrs keeps the addresses where a function really returns. Delve's list has those first,
// in order, and then the calls to runtime.deferreturn: stopping there as well would report a
// function as over before its deferred functions ran, and those can be half of a pass (the status of
// a PXC or PSMDB cluster is written in one).
func opdReturnAddrs(addrs []uint64) []uint64 {
	for i := 1; i < len(addrs); i++ {
		if addrs[i] < addrs[i-1] {
			return addrs[:i]
		}
	}
	return addrs
}
