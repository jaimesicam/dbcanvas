package main

import (
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opdsnapread.go: the part of a snapshot that needs the operator paused. The stacks say what each
// goroutine does; which object, which server, which lock and since when are values in its frames.
// A value in a frame costs a fraction of a millisecond, a variable of a package about 30 ms, so the
// goroutines that matter are asked first and the package variables only when nothing else tells the
// time.

const (
	opdSnapMaxEval = 40
	opdSnapBudget  = 250 * time.Millisecond
)

// opdSnapFact is what was read for one goroutine. Times are Go's monotonic clock (nanoseconds).
type opdSnapFact struct {
	Controller string
	Object     string // ns/name
	PassWall   int64  // when the pass began, unix ns
	PassMono   int64  // the same, counted from the start of the process

	Addr           string // the address it waits for: 10.42.0.12:3306
	Host           string // as the program wrote it: check.percona.com, odps-mysql-2:3306
	Method, Path   string
	Pod, PodNS     string // exec
	Container      string
	Detail         string // statement or command, masked
	Silent         []string
	Lock           uint64 // address of the lock it waits for
	LockName       string
	Holder         int64
	Since          int64 // exact start of the wait
	Until          int64 // when it ends or gives up
	SleepNS        int64
	CronObj        string
	NextJob        int64 // unix ns
	heldLock       uint64
	heldName       string
	heldLockLooked bool
}

type opdSnapData struct {
	Gs    []*opdSnapG
	Facts map[int64]*opdSnapFact
	Now   int64 // the monotonic clock at the halt, 0 when unknown
	Start int64 // the monotonic clock when the process began, as near as it is known
	Evals int
	Took  time.Duration
}

func (d *opdSnapData) fact(id int64) *opdSnapFact {
	f := d.Facts[id]
	if f == nil {
		f = &opdSnapFact{}
		d.Facts[id] = f
	}
	return f
}

type opdSnapReader struct {
	in    *opdSnapIn
	d     *opdSnapData
	begin time.Time
}

func (r *opdSnapReader) left() time.Duration { return opdSnapBudget - time.Since(r.begin) }

func (r *opdSnapReader) eval(g int64, frame int, expr string) (dlvVariable, bool) {
	if r.in.Eval == nil || frame < 0 || r.d.Evals >= opdSnapMaxEval || r.left() <= 0 {
		return dlvVariable{}, false
	}
	r.d.Evals++
	v, err := r.in.Eval(g, frame, expr)
	return v, err == nil && v.Unreadable == ""
}

func (r *opdSnapReader) str(g int64, frame int, expr string) string {
	v, ok := r.eval(g, frame, expr)
	if !ok || v.Kind != 24 {
		return ""
	}
	return opdSnapStr(v)
}

func (r *opdSnapReader) num(g int64, frame int, expr string) (int64, bool) {
	v, ok := r.eval(g, frame, expr)
	if !ok {
		return 0, false
	}
	return opdSnapNum(v.Value)
}

// opdSnapNum reads a number as Delve writes it: 15000000000, or with the name of a constant that
// happens to have the same value, "net.defaultTCPKeepAliveInterval (15000000000)".
func opdSnapNum(s string) (int64, bool) {
	if i := strings.LastIndexByte(s, '('); i >= 0 && strings.HasSuffix(s, ")") {
		s = s[i+1 : len(s)-1]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// opdSnapStr is a string value; one that was cut says so.
func opdSnapStr(v dlvVariable) string {
	if v.Len > int64(len(v.Value)) {
		return v.Value + "…"
	}
	return v.Value
}

// opdSnapBehind follows pointers and interfaces to the value.
func opdSnapBehind(v dlvVariable) dlvVariable {
	for (v.Kind == 22 || v.Kind == 20) && len(v.Children) == 1 {
		v = v.Children[0]
	}
	return v
}

func opdSnapField(v dlvVariable, name string) (dlvVariable, bool) {
	v = opdSnapBehind(v)
	for _, c := range v.Children {
		if c.Name == name {
			return c, true
		}
	}
	return dlvVariable{}, false
}

// opdSnapPointer is the address a pointer holds.
func opdSnapPointer(v dlvVariable) uint64 {
	if v.Kind != 22 {
		return v.Addr
	}
	if len(v.Children) == 1 && v.Children[0].Addr != 0 {
		return v.Children[0].Addr
	}
	n, _ := strconv.ParseUint(v.Value, 0, 64)
	return n
}

// opdSnapNSName reads a reconcile request or a NamespacedName.
func opdSnapNSName(v dlvVariable) string {
	if in, ok := opdSnapField(v, "NamespacedName"); ok {
		v = in
	}
	name, ok := opdSnapField(v, "Name")
	if !ok || name.Value == "" {
		return ""
	}
	if ns, _ := opdSnapField(v, "Namespace"); ns.Value != "" {
		return ns.Value + "/" + name.Value
	}
	return name.Value
}

// opdSnapTime reads a time.Time: the wall clock in unix ns, and the monotonic one counted from the
// start of the process when the value carries it (time/time.go says how the two are packed).
func opdSnapTime(v dlvVariable) (wall, mono int64) {
	w, ok1 := opdSnapField(v, "wall")
	e, ok2 := opdSnapField(v, "ext")
	if !ok1 || !ok2 {
		return 0, 0
	}
	wv, err1 := strconv.ParseUint(w.Value, 10, 64)
	ext, err2 := strconv.ParseInt(e.Value, 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	nsec := int64(wv & (1<<30 - 1))
	if wv>>63 == 1 {
		return (int64(wv<<1>>31)-2682288000)*1e9 + nsec, ext
	}
	if ext == 0 {
		return 0, 0
	}
	const year1 = 62135596800 // seconds from year 1 to 1970
	if ext-year1 > 1<<33 || ext < year1 {
		return 0, 0
	}
	return (ext-year1)*1e9 + nsec, 0
}

// opdSnapAddr reads a net.Addr: the address and port behind it.
func opdSnapAddr(v dlvVariable) string {
	v = opdSnapBehind(v)
	ip, ok := opdSnapField(v, "IP")
	port, ok2 := opdSnapField(v, "Port")
	if !ok || !ok2 || (len(ip.Children) != 4 && len(ip.Children) != 16) {
		return ""
	}
	b := make(net.IP, len(ip.Children))
	for i, c := range ip.Children {
		n, err := strconv.Atoi(c.Value)
		if err != nil {
			return ""
		}
		b[i] = byte(n)
	}
	return net.JoinHostPort(b.String(), port.Value)
}

// A password in the user:password@host form that needs no scheme in front, as mysqlsh --uri takes it.
var opdSnapUserInfo = regexp.MustCompile(`([\w.\-%]+:)[^\s"'@/]+@`)

// opdSnapMask makes a statement or a command fit to show: one line, no secrets, not endless.
func opdSnapMask(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = k8sMaskText(s)
	s = opdSnapUserInfo.ReplaceAllString(s, "${1}"+k8sMasked+"@")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// opdSnapRead does the part that needs the operator paused (locks, peers, objects), fast;
// opdSnapBuild the rest after it runs again.
func opdSnapRead(in *opdSnapIn) any {
	r := &opdSnapReader{in: in, begin: time.Now()}
	d := &opdSnapData{Facts: map[int64]*opdSnapFact{}}
	r.d = d
	d.Gs = opdSnapStacks(in)

	// The goroutines a hang is made of: passes, scheduled jobs, the operator's own background work.
	var busy, idle []*opdSnapG
	for _, g := range d.Gs {
		switch {
		case g.Idle:
			if g.Purpose == "worker" {
				idle = append(idle, g)
			}
		case g.Purpose == "worker" || g.Purpose == "cron" || g.Purpose == "other":
			busy = append(busy, g)
		}
	}
	rank := map[string]int{"worker": 0, "cron": 1, "other": 2}
	sort.SliceStable(busy, func(i, j int) bool { return rank[busy[i].Purpose] < rank[busy[j].Purpose] })

	for i, g := range busy {
		if g.Purpose == "worker" && i < 8 {
			r.pass(g)
		}
	}
	for _, g := range busy {
		if g.Kind == "mutex" {
			r.lock(g, busy)
		}
	}
	for _, g := range busy {
		if g.Purpose == "cron" {
			r.job(g)
		}
	}
	for _, g := range busy {
		if g.Kind != "mutex" {
			r.wait(g)
		}
	}
	r.clock()
	for i, g := range idle {
		if i < 10 {
			if s := r.str(g.ID, g.find(opdSnapNext), "c.Name"); s != "" {
				d.fact(g.ID).Controller = s
			}
		}
	}
	conns := 0
	for _, g := range d.Gs {
		if g.has("robfig/cron/v3.(*Cron).run") {
			if v, ok := r.eval(g.ID, g.find("robfig/cron/v3.(*Cron).run"), "c.entries[0].Next"); ok {
				d.fact(g.ID).NextJob, _ = opdSnapTime(v)
			}
		}
		if g.What == "net" && g.match(opdSnapReadLp) >= 0 && conns < 4 {
			conns++
			r.peer(g)
		}
	}
	d.Took = time.Since(r.begin)
	return d
}

// pass reads the controller, the object in hand and when the pass began.
func (r *opdSnapReader) pass(g *opdSnapG) {
	f, at := r.d.fact(g.ID), g.find(opdSnapHandler)
	if v, ok := r.eval(g.ID, at, "req"); ok {
		f.Object = opdSnapNSName(v)
		if f.Object == "" { // loaded one level deep only
			if name := r.str(g.ID, at, "req.NamespacedName.Name"); name != "" {
				f.Object = strings.TrimPrefix(r.str(g.ID, at, "req.NamespacedName.Namespace")+"/"+name, "/")
			}
		}
	}
	f.Controller = r.str(g.ID, at, "c.Name")
	if v, ok := r.eval(g.ID, at, "reconcileStartTS"); ok {
		f.PassWall, f.PassMono = opdSnapTime(v)
	}
}

// job finds the object a scheduled job works on: the operators' closures keep it as cr.
func (r *opdSnapReader) job(g *opdSnapG) {
	at := g.ownBottom()
	if at < 0 {
		return
	}
	if name := r.str(g.ID, at, "cr.ObjectMeta.Name"); name != "" {
		r.d.fact(g.ID).CronObj = strings.TrimPrefix(r.str(g.ID, at, "cr.ObjectMeta.Namespace")+"/"+name, "/")
	}
}

// lock finds which lock a goroutine waits for, since when, and who has it. Go does not record the
// owner of a mutex, so the owner is the goroutine whose frames hold the same lock past the line that
// took it: the lock per cluster of the PXC and MongoDB operators by its address, any other one when
// exactly one goroutine is further down the function that waits.
func (r *opdSnapReader) lock(g *opdSnapG, busy []*opdSnapG) {
	f := r.d.fact(g.ID)
	name := "m"
	if g.What == "rwmutex" {
		name = "rw"
	}
	if v, ok := r.eval(g.ID, g.At, name); ok {
		f.Lock = opdSnapPointer(v)
	}
	if i := g.find("internal/sync.(*Mutex).lockSlow", "sync.(*Mutex).lockSlow"); i >= 0 {
		if n, ok := r.num(g.ID, i, "waitStartTime"); ok && n > 0 {
			f.Since = n
		}
	}
	if f.Lock != 0 {
		for _, o := range busy {
			if o == g || (o.Kind == "mutex" && r.d.fact(o.ID).Lock == f.Lock) {
				continue
			}
			if addr, what := r.held(o); addr == f.Lock {
				f.Holder, f.LockName = o.ID, what
				return
			}
		}
		if addr, what := r.held(g); addr == f.Lock {
			f.LockName = what
			return
		}
	}
	// Any other lock: the function that waits for it, and one goroutine beyond that line.
	at := g.At + 1
	if at >= len(g.Stack) {
		return
	}
	var holder int64
	n := 0
	for _, o := range r.d.Gs {
		if o == g {
			continue
		}
		for i, fn := range o.Bare {
			if fn == g.Bare[at] && o.Stack[i].Line > g.Stack[at].Line && opdSnapIsMethod(fn) {
				holder = o.ID
				n++
				break
			}
		}
	}
	if n == 1 {
		f.Holder = holder
	}
}

func opdSnapIsMethod(fn string) bool { return strings.Contains(fn, ".(*") }

// held is the lock per cluster a pass or a version check has (or waits for): both keep it as l.
func (r *opdSnapReader) held(g *opdSnapG) (uint64, string) {
	f := r.d.fact(g.ID)
	if f.heldLockLooked {
		return f.heldLock, f.heldName
	}
	f.heldLockLooked = true
	at := g.ownBottom()
	if at < 0 {
		return 0, ""
	}
	if fn := opdSnapFunc(g.Bare[at]); fn != "Reconcile" && !strings.HasPrefix(fn, "scheduleEnsure") {
		return 0, ""
	}
	if v, ok := r.eval(g.ID, at, "l.statusMutex"); ok {
		f.heldLock, f.heldName = opdSnapPointer(v), "statusMutex"
	}
	return f.heldLock, f.heldName
}

// wait reads what a goroutine waits for outside the operator.
func (r *opdSnapReader) wait(g *opdSnapG) {
	f := r.d.fact(g.ID)
	if i := g.match(opdSnapSQLRe); i >= 0 && !strings.Contains(g.Bare[i], "Ping") && !strings.Contains(g.Bare[i], "Begin") {
		f.Detail = opdSnapMask(r.str(g.ID, i, "query"))
	}
	switch g.What {
	case "exec":
		if strings.Contains(g.Bare[g.At], "NewPodExecutor") {
			f.PodNS, f.Pod, f.Container = r.str(g.ID, g.At, "namespace"), r.str(g.ID, g.At, "pod"), r.str(g.ID, g.At, "container")
		} else {
			f.PodNS, f.Pod = r.str(g.ID, g.At, "pod.ObjectMeta.Namespace"), r.str(g.ID, g.At, "pod.ObjectMeta.Name")
			f.Container = r.str(g.ID, g.At, "containerName")
		}
		if v, ok := r.eval(g.ID, g.At, "command"); ok {
			var words []string
			for _, c := range v.Children {
				words = append(words, opdSnapStr(c))
			}
			f.Detail = opdSnapMask(strings.Join(words, " "))
		}
	case "http":
		if i := g.match(opdSnapHTTPDo); i >= 0 {
			f.Method, f.Path, f.Host = r.str(g.ID, i, "req.Method"), r.str(g.ID, i, "req.URL.Path"), r.str(g.ID, i, "req.URL.Host")
		}
	case "dial":
		f.Host = r.str(g.ID, g.At, "address")
	case "dns":
		f.Host = r.str(g.ID, g.At, "host")
	case "net":
		r.peer(g)
		r.deadline(g)
	case "mongo":
		r.members(f)
	case "sleep":
		if n, ok := r.num(g.ID, g.At, "ns"); ok {
			f.SleepNS = n
		} else if n, ok := r.num(g.ID, g.At, "d"); ok {
			f.SleepNS = n
		}
		if i := g.find("runtime.timeSleep", "time.Sleep"); i >= 0 {
			if n, ok := r.num(g.ID, i, "gp.sleepWhen"); ok && n > 0 {
				f.Until = n
				if f.SleepNS > 0 {
					f.Since = n - f.SleepNS
				}
			}
		}
	}
}

func (r *opdSnapReader) peer(g *opdSnapG) {
	f := r.d.fact(g.ID)
	if v, ok := r.eval(g.ID, g.At, "fd.raddr"); ok {
		f.Addr = opdSnapAddr(v)
		if f.Addr == "" { // loaded one level less than asked for
			if v, ok := r.eval(g.ID, g.At, "*fd.raddr.(*net.TCPAddr)"); ok {
				f.Addr = opdSnapAddr(v)
			}
		}
	}
}

// deadline reads when a network read gives up. The MySQL driver sets its read timeout right before
// it reads, so that also says when the wait began, to the nanosecond.
func (r *opdSnapReader) deadline(g *opdSnapG) {
	f := r.d.fact(g.ID)
	ctx, ok := r.num(g.ID, g.At, "fd.pfd.pd.runtimeCtx")
	if !ok || ctx == 0 {
		return
	}
	which := "rd"
	if strings.HasSuffix(g.Bare[g.At], ".Write") || strings.HasSuffix(g.Bare[g.At], ".connect") {
		which = "wd"
	}
	when, ok := r.num(g.ID, g.At, fmt.Sprintf("(*(*runtime.pollDesc)(%#x)).%s", ctx, which))
	if !ok || when <= 0 {
		return
	}
	f.Until = when
	if i := g.find("mysql.(*mysqlConn).readWithTimeout"); i >= 0 && which == "rd" {
		if n, ok := r.num(g.ID, i, "mc.cfg.ReadTimeout"); ok && n > 0 {
			f.Since = when - n
		}
	}
}

// members finds which members of a MongoDB cluster do not answer: the driver keeps one goroutine per
// member, and the one that hangs is still opening its connection.
func (r *opdSnapReader) members(f *opdSnapFact) {
	type mon struct {
		g    *opdSnapG
		rank int
	}
	var ms []mon
	for _, g := range r.d.Gs {
		if g.What != "net" && g.What != "dial" || g.find("topology.(*Server).update") < 0 {
			continue
		}
		switch {
		case g.What == "dial" || g.find("tls.(*Conn).clientHandshake") >= 0:
			ms = append(ms, mon{g, 0}) // not even connected
		case g.find("topology.doHandshake") >= 0:
			ms = append(ms, mon{g, 1})
		}
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].rank < ms[j].rank })
	for i, m := range ms {
		if i == 3 || m.rank != ms[0].rank {
			break
		}
		if m.g.What == "dial" {
			if s := r.str(m.g.ID, m.g.At, "address"); s != "" {
				f.Silent = append(f.Silent, s)
			}
			continue
		}
		r.peer(m.g)
		if a := r.d.fact(m.g.ID).Addr; a != "" {
			f.Silent = append(f.Silent, a)
		}
	}
}

// opdSnapGCAt remembers where the two stamps are in memory, per operator binary: found by name they
// cost 30 to 90 ms each, by address well under one.
var opdSnapGCAt = struct {
	sync.Mutex
	at map[string][2]uint64
}{at: map[string][2]uint64{}}

// lastGC reads when the last garbage collection ended on both clocks.
func (r *opdSnapReader) lastGC(g, newest int64) (wall, mono int64, ok bool) {
	// The collector runs at least every two minutes. An address from another build reads as nonsense.
	sane := func() bool {
		d := r.in.At.UnixNano() - wall
		return ok && mono >= newest && d > -int64(time.Hour) && d < int64(time.Hour)
	}
	key := fmt.Sprintf("%+v", r.in.Target)
	opdSnapGCAt.Lock()
	at := opdSnapGCAt.at[key]
	opdSnapGCAt.Unlock()
	if at[0] != 0 && at[1] != 0 {
		var ok1, ok2 bool
		wall, ok1 = r.num(g, 0, fmt.Sprintf("*(*uint64)(%#x)", at[0]))
		mono, ok2 = r.num(g, 0, fmt.Sprintf("*(*uint64)(%#x)", at[1]))
		if ok = ok1 && ok2; sane() {
			return wall, mono, true
		}
	}
	w, ok1 := r.eval(g, 0, "runtime.memstats.last_gc_unix")
	m, ok2 := r.eval(g, 0, "runtime.memstats.last_gc_nanotime")
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	wall, ok1 = opdSnapNum(w.Value)
	mono, ok2 = opdSnapNum(m.Value)
	if ok = ok1 && ok2; !sane() {
		return 0, 0, false
	}
	opdSnapGCAt.Lock()
	opdSnapGCAt.at[key] = [2]uint64{w.Addr, m.Addr}
	opdSnapGCAt.Unlock()
	return wall, mono, true
}

// clock works out the monotonic time of the halt. Go keeps the start of a wait on that clock, and
// only from the first garbage collection that saw the goroutine waiting (runtime/mgcmark.go), so a
// wait is known to be at least so long, and a goroutine without a time began after the last one.
//
// A pass carries both clocks. Counted from the start of the process, its monotonic one needs that
// start: the oldest wait of all is from the first collection, a few milliseconds after it. With no
// pass in hand the runtime's own two stamps of its last collection are read, at 30 ms each.
func (r *opdSnapReader) clock() {
	d, at := r.d, r.in.At.UnixNano()
	var oldest, newest int64
	for _, g := range d.Gs {
		if g.WaitSince > 0 && (oldest == 0 || g.WaitSince < oldest) {
			oldest = g.WaitSince
		}
		newest = max(newest, g.WaitSince)
	}
	d.Start = oldest
	for _, g := range d.Gs {
		if f := d.Facts[g.ID]; f != nil && f.PassMono > 0 && oldest > 0 {
			d.Now = oldest + f.PassMono + (at - f.PassWall)
			break
		}
	}
	if d.Now == 0 && len(d.Gs) > 0 && r.left() > 100*time.Millisecond {
		g := d.Gs[0]
		for _, c := range d.Gs {
			if len(c.Stack) > 0 {
				g = c
				break
			}
		}
		if wall, mono, ok := r.lastGC(g.ID, newest); ok {
			d.Now = mono + (at - wall)
		}
	}
	// The operator's clock and ours can differ: nothing began after the halt.
	for _, f := range d.Facts {
		newest = max(newest, f.Since)
		if d.Start > 0 && f.PassMono > 0 {
			newest = max(newest, d.Start+f.PassMono)
		}
	}
	if d.Now < newest {
		d.Now = newest
	}
}
