package main

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opdsnapbuild.go: the page of a snapshot, made after the operator runs again. Pure: the same
// stacks and values give the same words.

const (
	opdSnapSlow  = 5 * time.Second  // longer than a healthy answer takes
	opdSnapStuck = 30 * time.Second // nothing in a pass should wait so long
)

// opdSnapDur is a length of time as a person says it.
func opdSnapDur(d time.Duration) string {
	switch {
	case d < 0:
		return "0 s"
	case d < time.Millisecond:
		return "under 1 ms"
	case d < 95*time.Millisecond:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	case d < 9950*time.Millisecond:
		return strings.Replace(fmt.Sprintf("%.1f s", d.Seconds()), ".0 s", " s", 1)
	case d < 2*time.Minute:
		return fmt.Sprintf("%.0f s", d.Seconds())
	case d < 2*time.Hour:
		return fmt.Sprintf("%.0f min", d.Minutes())
	case d < 48*time.Hour:
		return fmt.Sprintf("%.0f h", d.Hours())
	}
	return fmt.Sprintf("%.0f days", d.Hours()/24)
}

func opdSnapShort(object string) string { return object[strings.LastIndexByte(object, '/')+1:] }

// opdSnapPorts name what usually listens on a port, when the frames do not say.
var opdSnapPorts = map[string]string{
	"3306": "MySQL", "3307": "MySQL", "33062": "MySQL", "33060": "MySQL", "27017": "MongoDB", "27018": "MongoDB", "27019": "MongoDB",
	"5432": "PostgreSQL", "6432": "PgBouncer", "6032": "ProxySQL", "6033": "ProxySQL", "8008": "Patroni", "3000": "Orchestrator",
}

type opdSnapBuilder struct {
	in    *opdSnapIn
	d     *opdSnapData
	byID  map[int64]*opdSnapG
	rows  map[int64]*opdGo
	prev  map[int64]opdGo
	pods  map[string][2]string
	lastG int64 // the newest start of a wait Go has recorded: about the last garbage collection
}

func (b *opdSnapBuilder) pod(ip string) (ns, name string) {
	if b.in.Pod == nil || ip == "" {
		return "", ""
	}
	p, ok := b.pods[ip]
	if !ok {
		p[0], p[1] = b.in.Pod(ip)
		b.pods[ip] = p
	}
	return p[0], p[1]
}

// place names an address: the pod or Service behind it when it is known. pod is "ns/name", empty
// for anything that is not a pod.
func (b *opdSnapBuilder) place(addr string) (text, pod string) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ns, name := b.pod(host)
	switch {
	case name == "" && net.ParseIP(host) == nil && host != "":
		// odps-mysql-2.odps-mysql.default is a pod, odpxc-haproxy.default a Service. A name on the
		// internet can look the same, so the last word has to be a namespace that is in play.
		p := strings.Split(strings.TrimSuffix(strings.TrimSuffix(host, ".cluster.local"), ".svc"), ".")
		if n := len(p); (n == 2 || n == 3) && b.namespace(p[n-1]) {
			if n == 3 {
				return fmt.Sprintf("%s (%s)", p[0], addr), p[2] + "/" + p[0]
			}
			return fmt.Sprintf("the Service %s (%s)", p[0], addr), ""
		}
		return addr, ""
	case name == "":
		return addr, ""
	case strings.HasPrefix(name, "svc/"):
		name = strings.TrimPrefix(name, "svc/")
		if name == "kubernetes" && ns == "default" {
			return "the Kubernetes API server", ""
		}
		return fmt.Sprintf("the Service %s (%s)", name, addr), ""
	}
	return fmt.Sprintf("%s (%s)", name, addr), ns + "/" + name
}

func (b *opdSnapBuilder) namespace(ns string) bool {
	if ns != "" && ns == b.in.Target.Namespace {
		return true
	}
	for _, f := range b.d.Facts {
		if strings.HasPrefix(f.Object, ns+"/") {
			return true
		}
	}
	return false
}

func (g *opdSnapG) service(addr string) string {
	switch {
	case g.has("go-sql-driver/mysql."):
		return "MySQL"
	case g.has("mongo-driver"):
		return "MongoDB"
	case g.has("jackc/pgx") || g.has("lib/pq."):
		return "PostgreSQL"
	}
	_, port, _ := net.SplitHostPort(addr)
	return opdSnapPorts[port]
}

// waitOf puts a goroutine's wait in words that follow "waits for".
func (b *opdSnapBuilder) waitOf(g *opdSnapG) opdWait {
	f := b.d.Facts[g.ID]
	if f == nil {
		f = &opdSnapFact{}
	}
	w := opdWait{Kind: g.Kind, Detail: f.Detail, Until: b.wall(f.Until)}
	if g.Idle {
		w.Kind, w.Text = "idle", g.IdleText
		if f.NextJob > 0 {
			w.Until = f.NextJob / 1e6
			w.Text = "the next scheduled job, in " + opdSnapDur(time.Duration(f.NextJob-b.in.At.UnixNano()))
		}
		if f.Addr != "" {
			text, pod := b.place(f.Addr)
			w.Peer, w.Pod, w.Text = f.Addr, pod, "the next answer from "+text
		}
		return w
	}
	switch g.What {
	case "mutex", "rwmutex":
		w.Lock = "lock"
		if f.LockName != "" {
			w.Lock = "lock for the cluster (" + f.LockName + ")"
			for _, id := range []int64{g.ID, f.Holder} {
				if o := opdSnapShort(b.object(id)); o != "" {
					w.Lock = "lock for " + o + " (" + f.LockName + ")"
					break
				}
			}
		} else if at := g.At + 1; at < len(g.Bare) {
			w.Lock = "lock taken in " + opdSnapSpec(g.Bare[at])
		}
		w.Text = "the " + w.Lock
		if h := b.byID[f.Holder]; h != nil {
			w.Holder = f.Holder
			w.Text += ", held by the " + b.name(h)
		}
	case "exec", "stream":
		w.Text = "a command to finish in a pod"
		if f.Pod != "" {
			w.Pod = strings.TrimPrefix(f.PodNS+"/"+f.Pod, "/")
			w.Text = "a command to finish in " + f.Pod
			if f.Container != "" {
				w.Text += ", container " + f.Container
			}
		}
	case "http":
		req := strings.TrimSpace(f.Method + " " + f.Path)
		w.Detail = opdSnapMask(req)
		w.Peer = f.Host
		switch host, _, _ := strings.Cut(f.Host, ":"); {
		case g.has("k8s.io/client-go/rest."):
			w.Text = "an answer from the Kubernetes API server"
		case f.Host != "":
			w.Text = "an answer from " + f.Host
			if _, pod := b.place(f.Host); pod != "" {
				w.Pod = pod
				w.Text = "an answer from " + opdSnapShort(pod) + " (" + f.Host + ")"
			} else if _, name := b.pod(host); name != "" {
				w.Text = "an answer from the Service " + strings.TrimPrefix(name, "svc/")
			}
		default:
			w.Text = "an answer to an HTTP request"
		}
	case "dial":
		w.Peer = f.Host
		w.Text = "a connection to open"
		if f.Host != "" {
			text, pod := b.place(f.Host)
			w.Pod, w.Text = pod, "a connection to "+text+" to open"
			if svc := g.service(f.Host); svc != "" {
				w.Text = "a connection to " + svc + " on " + text + " to open"
			}
		}
	case "dns":
		w.Peer = f.Host
		w.Text = "the address of a host name (DNS)"
		if f.Host != "" {
			w.Text = "the address of " + f.Host + " (DNS)"
		}
	case "net":
		w.Peer = f.Addr
		what, text := "an answer", "the network"
		if f.Addr != "" {
			text, w.Pod = b.place(f.Addr)
		}
		if svc := g.service(f.Addr); svc != "" && text == "the network" {
			text = svc
		} else if svc != "" {
			text = svc + " on " + text
		}
		switch fn := g.Bare[g.At]; {
		case strings.HasSuffix(fn, ".Write"):
			w.Text = text + " to take what it sends"
		case strings.HasSuffix(fn, ".connect"):
			w.Text = "a connection to " + text + " to open"
		case g.find("mysql.(*mysqlConn).readHandshakePacket", "tls.(*Conn).clientHandshake") >= 0:
			w.Text = "the first word of " + text + " on a new connection"
		default:
			w.Text = what + " from " + text
		}
	case "mongo":
		w.Text = "a MongoDB member that can take the command"
		if len(f.Silent) > 0 {
			var names []string
			for i, a := range f.Silent {
				text, pod := b.place(a)
				names = append(names, text)
				if i == 0 {
					w.Peer, w.Pod = a, pod
				}
			}
			verb := " has"
			if len(names) > 1 {
				verb = " have"
			}
			w.Text += "; " + opdSnapList(names) + verb + " not answered yet"
		}
	case "pool":
		w.Text = "a free connection of the database pool"
	case "ratelimit":
		w.Text = "its turn: the operator limits its own requests to the API server"
	case "cachesync":
		w.Text = "its copy of the cluster's objects to fill"
	case "poll":
		w.Text = "the next try of a check it repeats"
	case "sleep":
		w.Text = "a pause to end"
		if f.SleepNS > 0 {
			w.Text = "a pause of " + opdSnapDur(time.Duration(f.SleepNS)) + " to end"
		}
		if left := time.Duration(f.Until - b.d.Now); f.Until > 0 && b.d.Now > 0 && left >= time.Second {
			w.Text += ", " + opdSnapDur(left) + " left"
		}
	case "waitgroup":
		w.Text = "goroutines it started to finish"
	default:
		w.Text = map[string]string{
			"running": "nothing, it is working", "syscall": "the system", "gc": "the garbage collector", "sleep": "a pause to end",
			"chan": "another goroutine (a channel)", "select": "one of several things (select)", "cond": "a signal from another goroutine",
			"io": "the network", "idle": "work",
		}[g.Kind]
	}
	return w
}

func opdSnapList(s []string) string {
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// wall turns a time on the monotonic clock into unix ms, 0 when it is not known.
func (b *opdSnapBuilder) wall(mono int64) int64 {
	if mono <= 0 || b.d.Now <= 0 {
		return 0
	}
	return (b.in.At.UnixNano() + mono - b.d.Now) / 1e6
}

func (b *opdSnapBuilder) object(id int64) string {
	f := b.d.Facts[id]
	if f == nil {
		return ""
	}
	if f.Object != "" {
		return f.Object
	}
	return f.CronObj
}

// name is what a goroutine is called: "pxc worker", "version check".
func (b *opdSnapBuilder) name(g *opdSnapG) string {
	if g.Purpose != "worker" {
		return g.Name
	}
	c := ""
	if f := b.d.Facts[g.ID]; f != nil {
		c = f.Controller
	}
	if c == "" { // the package of its Reconcile: pxc, perconaservermongodb
		if i := g.ownBottom(); i >= 0 {
			c, _, _ = strings.Cut(opdSnapSpec(g.Bare[i]), ".")
		}
	}
	c = strings.TrimSuffix(strings.TrimSuffix(c, "-controller"), "controller")
	return strings.TrimSpace(c + " worker")
}

// passAge is how long a worker has been in its pass, less the time a debugger had it stopped.
func (b *opdSnapBuilder) passAge(g *opdSnapG) time.Duration {
	return b.running(b.passAgeWall(g))
}

// running takes the time a debugger had the operator stopped off a stretch that ends at the snapshot.
func (b *opdSnapBuilder) running(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	return d - opdHalted(b.in.Halts, b.in.At, d)
}

func (b *opdSnapBuilder) passAgeWall(g *opdSnapG) time.Duration {
	f := b.d.Facts[g.ID]
	if f == nil || f.PassWall == 0 {
		return -1
	}
	if f.PassMono > 0 && b.d.Now > 0 && b.d.Start > 0 {
		return max(time.Duration(b.d.Now-b.d.Start-f.PassMono), 0)
	}
	return max(time.Duration(b.in.At.UnixNano()-f.PassWall), 0)
}

// waited says how long a goroutine has waited, and how sure that is: "" exact, least, most.
func (b *opdSnapBuilder) waited(g *opdSnapG) (time.Duration, string) {
	d, how := b.waitedWall(g)
	return b.running(d), how
}

func (b *opdSnapBuilder) waitedWall(g *opdSnapG) (time.Duration, string) {
	if g.Kind == "running" {
		return -1, ""
	}
	now := b.d.Now
	if f := b.d.Facts[g.ID]; f != nil && f.Since > 0 && now > 0 {
		return max(time.Duration(now-f.Since), 0), ""
	}
	if now <= 0 {
		return -1, ""
	}
	if g.WaitSince > 0 {
		return max(time.Duration(now-g.WaitSince), 0), "least"
	}
	upper := time.Duration(-1)
	if b.lastG > 0 {
		upper = time.Duration(now - b.lastG)
	}
	if p := b.passAgeWall(g); p >= 0 && (upper < 0 || p < upper) {
		upper = p
	}
	return upper, "most"
}

func (b *opdSnapBuilder) frames(g *opdSnapG) []opdFrame {
	out := make([]opdFrame, 0, len(g.Stack))
	for i, f := range g.Stack {
		if f.fn() == "runtime.goexit" {
			continue
		}
		out = append(out, opdFrame{I: i, Name: f.fn(), File: g.Files[i], Line: f.Line, HasSource: g.Files[i] != "" && f.File != "<autogenerated>", Own: g.Own[i]})
	}
	return out
}

func opdSnapSameFrames(a, b []opdFrame) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Line != b[i].Line {
			return false
		}
	}
	return true
}

// stuck compares with the snapshot before: the same goroutine at the same line, waiting for the same
// thing, in the same pass. Known starts decide against it.
func (b *opdSnapBuilder) stuck(row *opdGo) {
	p, ok := b.prev[row.ID]
	gap := b.in.At.UnixMilli() - b.in.Prev.At
	if gap < 1000 { // two of the same moment say nothing about each other
		return
	}
	if !ok || row.Wait.Kind == "idle" || row.Wait.Kind == "running" || row.Wait.Kind == "gc" {
		return
	}
	if row.Purpose == "runtime" || row.Purpose == "watch" {
		return
	}
	if p.Wait.Kind != row.Wait.Kind || p.Wait.Peer != row.Wait.Peer || p.Wait.Pod != row.Wait.Pod || p.Wait.Detail != row.Wait.Detail ||
		p.Object != row.Object || !opdSnapSameFrames(p.Frames, row.Frames) {
		return
	}
	if d := p.PassStart - row.PassStart; p.PassStart > 0 && row.PassStart > 0 && (d > 1000 || d < -1000) {
		return
	}
	if row.SinceMs >= 0 && row.SinceHow != "least" && row.SinceMs < gap {
		return
	}
	row.Stuck = true
	least := gap
	if p.SinceMs > 0 && p.SinceHow != "most" {
		least += p.SinceMs
	}
	if row.SinceHow != "" || row.SinceMs < 0 {
		if row.SinceHow == "least" {
			least = max(least, row.SinceMs)
		}
		row.SinceMs, row.SinceHow = least, "least"
	}
}

// blocked is how long a row counts as held up, 0 when it is not.
func opdSnapBlocked(r *opdGo) time.Duration {
	switch r.Wait.Kind {
	case "sleep":
		// A worker that pauses and looks again holds its pass open: each pause is short, the pass is not.
		if r.Purpose == "worker" && r.PassMs >= opdSnapStuck.Milliseconds() {
			return opdSnapSlow
		}
		return 0
	case "idle", "running", "gc":
		return 0
	case "syscall", "select", "chan", "cond":
		if r.Purpose == "other" {
			return 0 // its own rhythm: nothing says how long is long
		}
	}
	if r.Purpose != "worker" && r.Purpose != "cron" && r.Purpose != "other" {
		return 0
	}
	if r.SinceMs >= 0 && r.SinceHow != "most" {
		return time.Duration(r.SinceMs) * time.Millisecond
	}
	if r.PassMs > 0 { // the wait is somewhere in this pass
		return time.Duration(r.PassMs) * time.Millisecond
	}
	return 0
}

func (b *opdSnapBuilder) row(g *opdSnapG) *opdGo {
	r := &opdGo{ID: g.ID, IDs: []int64{g.ID}, Count: 1, Name: b.name(g), Purpose: g.Purpose, Object: b.object(g.ID),
		Wait: b.waitOf(g), Frames: b.frames(g), Doing: g.Doing}
	if g.GoStatementLoc.Function != nil {
		r.Created = opdSnapSpec(g.GoStatementLoc.fn())
	}
	d, how := b.waited(g)
	r.SinceMs, r.SinceHow = -1, how
	if d >= 0 {
		r.SinceMs = d.Milliseconds()
	}
	if p := b.passAge(g); g.Purpose == "worker" && !g.Idle && p >= 0 {
		r.PassMs = p.Milliseconds()
		r.PassStart = b.d.Facts[g.ID].PassWall / 1e6
	}
	if b.in.Prev != nil {
		b.stuck(r)
	}
	switch t := opdSnapBlocked(r); {
	case t >= opdSnapStuck:
		r.Tone = "danger"
	case t >= opdSnapSlow || r.Stuck:
		r.Tone = "warn"
	case r.Wait.Kind == "idle" || r.Wait.Kind == "gc":
		r.Tone = "quiet"
	default:
		r.Tone = "ok"
	}
	return r
}

var opdSnapGroups = []struct{ Purpose, Label string }{
	{"worker", "Workers of the controllers"},
	{"cron", "Scheduled jobs"},
	{"other", "The operator's own background work"},
	{"watch", "Watches on the API server"},
	{"server", "Servers: metrics, health, webhooks"},
	{"runtime", "Go runtime, client libraries and the debugger"},
}

// opdSnapBuild puts the page together from the stacks and what opdSnapRead gave.
func opdSnapBuild(in *opdSnapIn, read any) *opdSnapshot {
	d, _ := read.(*opdSnapData)
	if d == nil {
		d = &opdSnapData{Gs: opdSnapStacks(in), Facts: map[int64]*opdSnapFact{}}
	}
	b := &opdSnapBuilder{in: in, d: d, byID: map[int64]*opdSnapG{}, rows: map[int64]*opdGo{}, prev: map[int64]opdGo{}, pods: map[string][2]string{}}
	for _, g := range d.Gs {
		b.byID[g.ID] = g
		b.lastG = max(b.lastG, g.WaitSince)
	}
	s := &opdSnapshot{ID: fmt.Sprintf("snap-%d", in.At.UnixMilli()), At: in.At.UnixMilli(), PausedUS: in.Paused.Microseconds(),
		Total: len(in.Goroutines), Groups: []opdGoGroup{}, Edges: []opdWaitEdge{}, Next: []opdNext{}}
	if in.Prev != nil {
		s.Than = in.Prev.ID
		for _, grp := range in.Prev.Groups {
			for _, r := range grp.Rows {
				for _, id := range r.IDs {
					b.prev[id] = r
				}
				b.prev[r.ID] = r
			}
		}
	}
	var active []*opdGo
	groups := map[string][]*opdGo{}
	folds := map[string]*opdGo{}
	totals := map[string]int{}
	for _, g := range d.Gs {
		r := b.row(g)
		b.rows[g.ID] = r
		totals[g.Purpose]++
		if !g.Idle && (g.Purpose == "worker" || g.Purpose == "cron" || g.Purpose == "other") {
			active = append(active, r)
			groups[g.Purpose] = append(groups[g.Purpose], r)
			continue
		}
		var key strings.Builder
		key.WriteString(r.Name + "\x00" + r.Object + "\x00" + r.Wait.Kind + "\x00" + r.Wait.Text)
		for _, f := range r.Frames {
			key.WriteString("\x00" + f.Name + ":" + strconv.Itoa(f.Line))
		}
		if o := folds[key.String()]; o != nil {
			o.Count++
			o.IDs = append(o.IDs, g.ID)
			if r.SinceHow != "most" && (r.SinceMs > o.SinceMs || o.SinceHow == "most") {
				o.SinceMs, o.SinceHow = r.SinceMs, r.SinceHow
			}
			continue
		}
		folds[key.String()] = r
		groups[g.Purpose] = append(groups[g.Purpose], r)
	}
	for _, p := range opdSnapGroups {
		rows := groups[p.Purpose]
		if len(rows) == 0 {
			continue
		}
		sort.SliceStable(rows, func(i, j int) bool {
			a, c := opdSnapBlocked(rows[i]), opdSnapBlocked(rows[j])
			if a != c {
				return a > c
			}
			if x, y := rows[i].Wait.Kind == "idle", rows[j].Wait.Kind == "idle"; x != y {
				return y
			}
			if rows[i].Count != rows[j].Count {
				return rows[i].Count > rows[j].Count
			}
			return rows[i].Name < rows[j].Name
		})
		grp := opdGoGroup{Purpose: p.Purpose, Label: p.Label, Folded: p.Purpose == "runtime", Total: totals[p.Purpose]}
		for _, r := range rows {
			grp.Rows = append(grp.Rows, *r)
		}
		s.Groups = append(s.Groups, grp)
	}
	for _, r := range active {
		s.Edges = append(s.Edges, b.edges(r)...)
	}
	b.verdict(s, active)
	return s
}

// edges are who waits on whom. A lock with a known holder leads to the holder, so that a chain can
// be read from goroutine to goroutine to the server at its end.
func (b *opdSnapBuilder) edges(r *opdGo) []opdWaitEdge {
	w := r.Wait
	switch {
	case w.Holder != 0:
		return []opdWaitEdge{{From: r.ID, To: fmt.Sprintf("g:%d", w.Holder), Text: w.Lock}}
	case w.Kind == "mutex":
		return []opdWaitEdge{{From: r.ID, To: fmt.Sprintf("lock:%#x", b.d.fact(r.ID).Lock), Text: w.Lock}}
	case w.Peer != "":
		return []opdWaitEdge{{From: r.ID, To: "peer:" + w.Peer, Text: w.Text}}
	case w.Pod != "":
		return []opdWaitEdge{{From: r.ID, To: "peer:" + w.Pod, Text: w.Text}}
	}
	return nil
}

// ---------------------------------------------------------------- the verdict

func opdSnapSpan(ms int64) string { return opdSnapDur(time.Duration(ms) * time.Millisecond) }

// says is one goroutine's wait as a sentence without its full stop.
func (b *opdSnapBuilder) says(r *opdGo) string {
	who := "The " + r.Name
	if r.Object != "" && r.Purpose != "worker" {
		who += " of " + opdSnapShort(r.Object)
	}
	if r.Wait.Kind == "running" {
		s := who + " is working"
		if r.Object != "" {
			s += " on " + opdSnapShort(r.Object)
		}
		if r.PassMs > 0 {
			s += ", " + opdSnapSpan(r.PassMs) + " into its pass"
		}
		return s
	}
	if r.Wait.Kind == "sleep" && r.Purpose == "worker" && r.PassMs >= opdSnapStuck.Milliseconds() {
		return fmt.Sprintf("%s is %s into its pass over %s: it repeats a check until that comes out right, and pauses between the tries", who, opdSnapSpan(r.PassMs), opdSnapShort(r.Object))
	}
	switch {
	case r.SinceMs >= 0 && r.SinceHow == "":
		s := fmt.Sprintf("%s has waited %s for %s", who, opdSnapSpan(r.SinceMs), r.Wait.Text)
		if r.PassMs > r.SinceMs+1000 {
			s += fmt.Sprintf(", %s into its pass over %s", opdSnapSpan(r.PassMs), opdSnapShort(r.Object))
		}
		return s
	case r.SinceMs >= 1000 && r.SinceHow == "least":
		s := fmt.Sprintf("%s has waited at least %s for %s", who, opdSnapSpan(r.SinceMs), r.Wait.Text)
		if r.PassMs > r.SinceMs+1000 {
			s += fmt.Sprintf(", %s into its pass over %s", opdSnapSpan(r.PassMs), opdSnapShort(r.Object))
		}
		return s
	case r.PassMs > 0:
		return fmt.Sprintf("%s is %s into its pass over %s and waits for %s", who, opdSnapSpan(r.PassMs), opdSnapShort(r.Object), r.Wait.Text)
	}
	return who + " waits for " + r.Wait.Text
}

func (b *opdSnapBuilder) verdict(s *opdSnapshot, active []*opdGo) {
	var worst *opdGo
	for _, r := range active {
		if t := opdSnapBlocked(r); (t >= opdSnapSlow || r.Stuck) && (worst == nil || t > opdSnapBlocked(worst)) {
			worst = r
		}
	}
	s.Tone = "ok"
	if worst == nil {
		b.fine(s, active)
		return
	}
	// Behind a lock stands whoever holds it: the end of the chain is the cause.
	root, seen := worst, map[int64]bool{worst.ID: true}
	deadlock := false
	for root.Wait.Holder != 0 {
		next := b.rows[root.Wait.Holder]
		if next == nil {
			break
		}
		if deadlock = seen[next.ID]; deadlock {
			break
		}
		seen[next.ID] = true
		root = next
	}
	said := map[int64]bool{root.ID: true}
	var out []string
	if deadlock {
		var names []string
		for id := range seen {
			said[id] = true
		}
		for _, r := range active {
			if seen[r.ID] {
				names = append(names, "the "+r.Name)
			}
		}
		out = append(out, "A deadlock: "+opdSnapList(names)+" each wait for a lock another of them holds. Only a restart of the operator ends it")
		s.Tone = "danger"
	} else {
		out = append(out, b.says(root))
		s.Tone = root.Tone
		if s.Tone == "ok" || s.Tone == "quiet" {
			s.Tone = worst.Tone
		}
		if root.Wait.Detail != "" {
			what := map[string]string{"exec": "The command is ", "io": "It asked "}[root.Wait.Kind]
			if b.byID[root.ID].match(opdSnapSQLRe) >= 0 {
				what = "The statement is "
			}
			if what != "" {
				out = append(out, what+root.Wait.Detail)
			}
		}
		if root.Doing != "" {
			out = append(out, "It is in "+root.Doing)
		}
	}
	// Who queues behind it, directly or through another lock.
	for changed := true; changed; {
		changed = false
		for _, r := range active {
			if said[r.ID] || r.Wait.Holder == 0 || !said[r.Wait.Holder] {
				continue
			}
			h := "It"
			if r.Wait.Holder != root.ID {
				h = "The " + b.rows[r.Wait.Holder].Name
			}
			t := ""
			if r.SinceMs >= 0 && r.SinceHow != "most" {
				t = ", for " + opdSnapSpan(r.SinceMs) + " so far"
			}
			out = append(out, fmt.Sprintf("%s holds the %s, so the %s queues behind it%s", h, r.Wait.Lock, r.Name, t))
			said[r.ID] = true
			changed = true
		}
	}
	if root.Stuck && opdSnapGap(b.in) > 0 {
		out = append(out, "It waited at the same line in the snapshot "+opdSnapSpan(opdSnapGap(b.in))+" before")
	}
	if root.Wait.Until > s.At && root.Wait.Kind != "sleep" {
		out = append(out, "It gives up by itself in "+opdSnapSpan(root.Wait.Until-s.At))
	}
	others := 0
	for _, r := range active {
		if said[r.ID] || (opdSnapBlocked(r) < opdSnapSlow && !r.Stuck) {
			continue
		}
		others++
		if others <= 3 {
			out = append(out, b.says(r))
			if r.Tone == "danger" {
				s.Tone = "danger"
			}
		}
	}
	if others > 3 {
		out = append(out, fmt.Sprintf("%d more goroutines wait as long", others-3))
	} else if others == 0 {
		out = append(out, "Nothing else in the operator waits for anything unusual")
	}
	s.Verdict = strings.Join(out, ". ") + "."
	b.next(s, root)
}

// opdSnapGap is the time between the two snapshots in ms.
func opdSnapGap(in *opdSnapIn) int64 {
	if in.Prev == nil {
		return 0
	}
	return in.At.UnixMilli() - in.Prev.At
}

func (b *opdSnapBuilder) fine(s *opdSnapshot, active []*opdGo) {
	var at []string
	var first *opdGo
	for _, r := range active {
		if r.Purpose != "worker" && r.Purpose != "cron" {
			continue
		}
		if first == nil {
			first = r
		}
		if len(at) < 3 {
			at = append(at, b.says(r))
		}
	}
	workers := 0
	for _, g := range b.d.Gs {
		if g.Purpose == "worker" {
			workers++
		}
	}
	switch {
	case len(b.d.Gs) == 0:
		s.Verdict, s.Tone = "No goroutines could be read.", "warn"
	case len(at) > 0:
		s.Verdict = "Nothing is stuck. " + strings.Join(at, ". ") + "."
	case workers == 0:
		s.Verdict, s.Tone = "No controller has started its workers: the operator reconciles nothing yet.", "warn"
	default:
		s.Verdict = "Nothing is stuck: the workers are idle, waiting for the next change."
	}
	b.next(s, first)
}

// ---------------------------------------------------------------- what to do next

func (b *opdSnapBuilder) next(s *opdSnapshot, root *opdGo) {
	add := func(n opdNext) { s.Next = append(s.Next, n) }
	t := b.in.Target
	slow := root != nil && s.Tone != "ok"
	if slow {
		if root.Wait.Pod != "" {
			pod := opdSnapShort(root.Wait.Pod)
			if root.Wait.Kind != "exec" {
				text := "See whether the question arrives and what comes back"
				if _, port, err := net.SplitHostPort(root.Wait.Peer); err == nil {
					text += " on port " + port
				}
				add(opdNext{ID: "packets", Label: "Capture packets to " + pod, Text: text, Arg: root.Wait.Pod})
			}
			add(opdNext{ID: "states", Label: "Open the pod in States", Text: "Its containers, probes and events", Arg: root.Wait.Pod})
		}
		add(opdNext{ID: "core", Label: "Take a core of the operator", Text: "A copy of its memory to read later, while it runs on", Arg: t.Deployment, G: root.ID})
		if g := b.byID[root.ID]; g != nil {
			if i := g.ownTop(); i >= 0 {
				add(opdNext{ID: "stop-on-return", Label: "Stop when " + opdSnapNamed(g.Bare[i]) + " returns", Text: "To see what it got", Arg: opdSnapSpec(g.Bare[i]), G: root.ID})
			}
		}
		add(opdNext{ID: "log", Label: "The operator's log of this pass", Arg: root.Object, G: root.ID})
	}
	if slow {
		ns, pod, _ := strings.Cut(root.Wait.Pod, "/")
		switch {
		case root.Wait.Pod != "":
			add(opdNext{ID: "kubectl", Label: "Look at the pod by hand", Arg: fmt.Sprintf("kubectl -n %s describe pod %s", ns, pod)})
		case strings.Contains(root.Wait.Text, "Kubernetes API server"):
			add(opdNext{ID: "kubectl", Label: "Ask the API server by hand", Arg: "kubectl get --raw '/readyz?verbose'"})
		}
	}
	if t.HostPort > 0 {
		dlv := fmt.Sprintf("dlv connect 127.0.0.1:%d\n(dlv) goroutines -with user -group userloc", t.HostPort)
		if slow {
			dlv += fmt.Sprintf("\n(dlv) goroutine %d bt", root.ID)
		}
		add(opdNext{ID: "kubectl", Label: "The same by hand", Text: "Delve halts the operator while it is connected: continue before you leave", Arg: dlv + "\n(dlv) continue"})
	}
}
