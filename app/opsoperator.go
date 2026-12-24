package main

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opsoperator.go: what the operators of a capture say. Their logs, line by line, as groups of one
// message each. The passes are in opsoperatorpass.go, the operator's own health and what it manages in
// opsoperatorhealth.go, the way to its source in opsoperatorcode.go.
//
// opdwReadLine (the Operator debugger's) reads the formats: the console one with JSON at the end, one
// JSON object a line, key=value and klog. Here come the line's own time, its place in the archive, and
// the object taken out of the message.

type opsOperatorView struct {
	Operators []opsOperatorOne `json:"operators"`
	Unserved  []opsOpUnserved  `json:"unserved"`       // resources that no operator of the capture looks after
	Note      string           `json:"note,omitempty"` // why there is nothing to show
}

type opsOperatorOne struct {
	Obj      *opsRef       `json:"obj,omitempty"` // the pod
	Kind     string        `json:"kind"`
	Version  string        `json:"version,omitempty"`
	Tone     string        `json:"tone"`
	Lead     string        `json:"lead"` // is the operator itself healthy, in a sentence
	Restarts int           `json:"restarts"`
	Groups   []opsMsgGroup `json:"groups"`

	ID       string            `json:"id"`    // ns/pod
	Label    string            `json:"label"` // "Percona Operator for MySQL (PXC)"
	Deploy   *opsRef           `json:"deploy,omitempty"`
	Files    []string          `json:"files"` // its logs in the archive
	From     int64             `json:"from,omitempty"`
	To       int64             `json:"to,omitempty"` // the window of the bars: the first line to the capture
	Lines    int               `json:"lines"`
	Errors   int               `json:"errors"`
	Warnings int               `json:"warnings"`
	Left     int               `json:"left,omitempty"` // groups not sent
	Passes   []opsPassSeries   `json:"passes"`
	PassNote string            `json:"passNote,omitempty"`
	Failing  string            `json:"failing,omitempty"` // the worst thing the passes say, in a sentence
	Waiting  []string          `json:"waiting,omitempty"` // what it says again and again that it waits for
	Health   []opsFact         `json:"health"`
	Watches  opsOpWatches      `json:"watches"`
	Owns     []opsOpOwned      `json:"owns"`
	Code     *opsOpCodeRelease `json:"code,omitempty"` // the source that can be opened

	lines map[string]opsOpAt // group id -> the line that stands for it
	leads string             // the state of the leader lease
	// unread: the middle of its log is not here (opsarchive.go keeps both ends of a large file).
	unread []opsOpGap
	text   map[string][]string // its logs, by line
}

// opsMsgGroup is one message of the operator with its variable parts taken out.
type opsMsgGroup struct {
	ID      string   `json:"id"`
	Sig     string   `json:"sig"` // the same message in another capture
	Level   string   `json:"level"`
	Message string   `json:"message"`
	Count   int      `json:"count"`
	First   int64    `json:"first,omitempty"`
	Last    int64    `json:"last,omitempty"`
	Bars    []int    `json:"bars,omitempty"`    // the rate over the window
	Obj     *opsRef  `json:"obj,omitempty"`     // what it is about
	Backoff string   `json:"backoff,omitempty"` // "every 15 s", "with a growing delay, 82 s now"
	Cite    *opsCite `json:"cite,omitempty"`
	Cluster string   `json:"cluster,omitempty"`

	Controller string     `json:"controller,omitempty"`
	Logger     string     `json:"logger,omitempty"`
	Values     []opsOpVar `json:"values,omitempty"`  // what else its lines name
	Frame      *opsFrame  `json:"frame,omitempty"`   // the first function of the operator in the stack trace
	Stack      []string   `json:"stack,omitempty"`   // the whole trace, folded
	Sample     string     `json:"sample,omitempty"`  // the last line, masked, without its trace
	Ongoing    bool       `json:"ongoing,omitempty"` // it still came back when the capture was taken
	Since      int64      `json:"since,omitempty"`   // since when without a break, when it is ongoing
}

// opsOpVar is a value that goes with a message and differs from line to line: "pod: rs0-0, rs0-1".
type opsOpVar struct {
	Name   string   `json:"name"`
	N      int      `json:"n"` // how many different ones
	Values []string `json:"values"`
}

type opsFrame struct {
	Func string `json:"func"`
	File string `json:"file"`
	Line int    `json:"line"`
}

// opsOpGap is the marker that stands for the lines not read: at a place in the short form, and the
// last line it stands for in the whole file.
type opsOpGap struct {
	file string
	at   int
	to   int
}

var opsOpGapLine = regexp.MustCompile(`^\[DBCanvas: lines [\d,]+ to ([\d,]+) `)

type opsOpAt struct {
	file      string
	line, end int
}

const (
	opsOpBars     = 48
	opsOpGroupMax = 250
	opsOpLineMax  = 400000 // lines of one log that are read; past that, the newest
)

// ---------------------------------------------------------------- which operator

// opsOpKinds: what the name of a Deployment, a pod or an image says, the longest names first.
var opsOpKinds = [][2]string{
	{"percona-xtradb-cluster-operator", "pxc"}, {"percona-server-mongodb-operator", "psmdb"}, {"percona-postgresql-operator", "pg"},
	{"percona-server-mysql-operator", "ps"}, {"everest-controller-manager", "everest"}, {"everest-operator", "everest"},
	{"cnpg-controller-manager", "cnpg"}, {"cloudnative-pg", "cnpg"}, {"psmdb-operator", "psmdb"}, {"pxc-operator", "pxc"},
	{"crunchy-postgres-operator", "pgo"}, {"postgres-operator", "pgo"}, {"pg-operator", "pg"}, {"ps-operator", "ps"},
}

var opsOpLabels = map[string]string{"pxc": "Percona Operator for MySQL (PXC)", "ps": "Percona Operator for MySQL (Percona Server)", "psmdb": "Percona Operator for MongoDB",
	"pg": "Percona Operator for PostgreSQL", "pgo": "Crunchy Postgres for Kubernetes", "cnpg": "CloudNativePG", "everest": "OpenEverest operator"}

func opsOpKindOf(name string) string {
	for _, k := range opsOpKinds {
		if strings.Contains(name, k[0]) {
			return k[1]
		}
	}
	if name == "pgo" || strings.HasPrefix(name, "pgo-") && !strings.Contains(name, "upgrade") {
		return "pgo"
	}
	return ""
}

// opsOperatorServes: the API groups whose resources each operator looks after.
var opsOperatorServes = map[string][]string{"pxc.percona.com": {"pxc"}, "ps.percona.com": {"ps"}, "psmdb.percona.com": {"psmdb"}, "pgv2.percona.com": {"pg"}, "upstream.pgv2.percona.com": {"pg"},
	"postgres-operator.crunchydata.com": {"pgo", "pg"}, "postgresql.cnpg.io": {"cnpg"}, "everest.percona.com": {"everest"}}

// opsOpPods are the pods of the operators: by the Deployment above them, or by name when the capture
// has the log and not the pod.
func opsOpPods(c *opsCase) (out []*opsOperatorOne) {
	seen := map[string]bool{}
	add := func(ns, name, kind string, pod, dep *opsObj) *opsOperatorOne {
		id := ns + "/" + name
		if seen[id] {
			return nil
		}
		seen[id] = true
		op := &opsOperatorOne{ID: id, Kind: kind, Label: orDefault(opsOpLabels[kind], "Operator "+name), Obj: &opsRef{Kind: "Pod", NS: ns, Name: name}, lines: map[string]opsOpAt{}, text: map[string][]string{}}
		if pod != nil {
			op.Obj = pod.Ref()
		}
		op.Deploy = dep.Ref()
		out = append(out, op)
		return op
	}
	kindOf := func(name string) string {
		if k := opsOpKindOf(name); k != "" {
			return k
		}
		if strings.HasSuffix(name, "-operator") {
			return "unknown"
		}
		return ""
	}
	held := map[*opsObj]bool{}
	for _, pod := range c.Kind("Pod") {
		var dep *opsObj
		for up, n := pod, 0; up != nil && n < 5; n++ {
			if up.Kind == "Deployment" {
				dep = up
				break
			}
			l := c.From(up, edgeOwns)
			if up = nil; len(l) > 0 {
				up = l[0]
			}
		}
		k := ""
		if dep != nil {
			k = kindOf(dep.Metadata.Name)
		} else if len(pod.Metadata.OwnerReferences) == 0 || pod.Metadata.OwnerReferences[0].Kind == "ReplicaSet" {
			k = opsOpKindOf(pod.Metadata.Name)
		}
		if k == "" || isSystemNamespace(pod.Metadata.Namespace) && k == "unknown" {
			continue
		}
		held[dep] = true
		add(pod.Metadata.Namespace, pod.Metadata.Name, k, pod, dep)
	}
	for key := range opPodLogIndex(c.Files) {
		if c.Obj("Pod", key[0], key[1]) == nil {
			if k := opsOpKindOf(key[1]); k != "" && !isSystemNamespace(key[0]) && opsOpGenerated.MatchString(key[1]) {
				add(key[0], key[1], k, nil, nil)
			}
		}
	}
	for _, dep := range c.Kind("Deployment") {
		if k := opsOpKindOf(dep.Metadata.Name); k != "" && !held[dep] {
			covered := slices.ContainsFunc(out, func(o *opsOperatorOne) bool {
				return o.Deploy == nil && o.Obj.NS == dep.Metadata.Namespace && strings.HasPrefix(o.Obj.Name, dep.Metadata.Name+"-")
			})
			if covered {
				for _, o := range out {
					if o.Deploy == nil && o.Obj.NS == dep.Metadata.Namespace && strings.HasPrefix(o.Obj.Name, dep.Metadata.Name+"-") {
						o.Deploy = dep.Ref()
					}
				}
				continue
			}
			if op := add(dep.Metadata.Namespace, dep.Metadata.Name, k, nil, dep); op != nil {
				op.Obj = nil
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

var opsOpGenerated = regexp.MustCompile(`-[a-z0-9]{6,10}-[a-z0-9]{5}$`) // a Deployment's pod

// ---------------------------------------------------------------- the lines

type opsOpLine struct {
	opdwLine
	at   opsOpAt
	when int64 // ms, the line's own time
	obj  *opsRef
	k, m string // opsOpKey's, worked out once
}

var (
	opsOpJSONTime = regexp.MustCompile(`"(?:ts|time|timestamp|T)"\s*:\s*(?:"([^"]+)"|(\d{9,}(?:\.\d+)?))`)
	opsOpLogfmt   = regexp.MustCompile(`(?:^|\s)time="?([^\s"]+)`)
	opsOpKlog     = regexp.MustCompile(`^[IWEF](\d\d)(\d\d) (\d\d:\d\d:\d\d(?:\.\d+)?)`)
)

// opsOpTime is the time a line says itself, 0 when it says none. A klog line has no year: near is a
// time close to it.
func opsOpTime(s string, near time.Time) int64 {
	t := strings.TrimSpace(s)
	if strings.HasPrefix(t, "{") {
		if m := opsOpJSONTime.FindStringSubmatch(t); m != nil {
			if m[2] != "" {
				f, _ := strconv.ParseFloat(m[2], 64)
				if f > 1e12 {
					return int64(f)
				}
				return int64(f * 1000)
			}
			return opsMS(m[1])
		}
		return 0
	}
	if m := opsOpKlog.FindStringSubmatch(t); m != nil {
		for _, y := range []int{near.UTC().Year(), near.UTC().Year() - 1} {
			if at, err := time.Parse("2006-01-02 15:04:05", strconv.Itoa(y)+"-"+m[1]+"-"+m[2]+" "+m[3]); err == nil && at.Before(near.Add(48*time.Hour)) {
				return at.UnixMilli()
			}
		}
		return 0
	}
	word, _, _ := strings.Cut(t, "\t")
	word, _, _ = strings.Cut(word, " ")
	if at := opsMS(word); at > 0 {
		return at
	}
	if m := opsOpLogfmt.FindStringSubmatch(t); m != nil {
		return opsMS(m[1])
	}
	return 0
}

// opsOpFiles are the logs of an operator's pod in the archive: the operator's own container where the
// capture kept one for each.
func opsOpFiles(c *opsCase, ns, pod string) []string {
	var own, all []string
	for name := range c.Files {
		p := strings.Split(name, "/")
		if len(p) != 3 || p[0] != ns || p[1] != pod || p[2] != "logs.txt" && !opIsContainerLog(p) {
			continue
		}
		all = append(all, name)
		if ct := strings.TrimSuffix(p[2], ".log"); strings.Contains(ct, "operator") || ct == "manager" {
			own = append(own, name)
		}
	}
	if len(own) > 0 {
		all = own
	}
	sort.Strings(all)
	// The log of the container before this one, on clusters DBCanvas runs.
	x := opsOpExtra(c)
	for _, name := range slices.Clone(all) {
		if l := x.Log(ns, pod, strings.TrimSuffix(path.Base(name), ".log")); l != nil && len(c.Files[l.File]) > 0 {
			all = append(all, l.File)
		}
	}
	return all
}

func opsOpRead(c *opsCase, op *opsOperatorOne, files []string) (out []*opsOpLine, lines int) {
	near := c.At
	if near.IsZero() {
		near = time.Now()
	}
	for _, file := range files {
		all := strings.Split(strings.TrimRight(string(c.Files[file]), "\n"), "\n")
		lines += len(all)
		op.text[file] = all
		from := max(0, len(all)-opsOpLineMax)
		var f opdwFolder
		var last *opsOpLine
		when := int64(0)
		for i := from; i < len(all); i++ {
			text := strings.TrimSuffix(all[i], "\r")
			at := int64(0)
			if strings.HasPrefix(text, "[DBCanvas: lines ") { // the middle of a large log, not read
				if m := opsOpGapLine.FindStringSubmatch(text); m != nil {
					to, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
					op.unread = append(op.unread, opsOpGap{file, i + 1, to})
				}
				f.last, last = nil, nil
				continue
			}
			if text != "" && text[0] != '\t' {
				at = opsOpTime(text, near)
			}
			// kubectl logs --timestamps puts a time before a line that has its own.
			if a, rest, ok := strings.Cut(text, " "); ok && at > 0 && opsMS(a) == at && opsOpTime(rest, near) > 0 {
				text = rest
			}
			l := f.take(0, text)
			if l == nil {
				if last != nil {
					last.at.end = i + 1
					last.opdwLine = *f.last
				}
				continue
			}
			if at > 0 {
				when = at
			}
			last = &opsOpLine{opdwLine: *l, at: opsOpAt{file, i + 1, i + 1}, when: when}
			out = append(out, last)
		}
	}
	first := int64(0) // lines before the first time
	for _, l := range out {
		if l.when > 0 {
			first = l.when
			break
		}
	}
	for _, l := range out {
		if l.when > 0 {
			break
		}
		l.when = first
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].when < out[j].when })
	return out, lines
}

// opsOpObjOf is the object a line is about: the one its controller reconciles, or one it names.
func opsOpObjOf(c *opsCase, l *opsOpLine) *opsRef {
	if l.Object != "" && l.kind != "" {
		ns, name, ok := strings.Cut(l.Object, "/")
		if !ok {
			ns, name = "", ns
		}
		if o := c.Obj(l.kind, ns, name); o != nil {
			return o.Ref()
		}
		return &opsRef{Kind: l.kind, NS: ns, Name: name}
	}
	if l.Controller != "" {
		return nil
	}
	ns, names := "", []string{}
	for _, f := range l.KV {
		switch strings.ToLower(f.Name) {
		case "namespace":
			ns = orDefault(ns, f.Value)
		case "name", "cluster", "clustername", "cr", "object", "request":
			v := f.Value
			if a, b, ok := strings.Cut(v, "/"); ok && !strings.ContainsAny(v, " {") {
				ns, v = orDefault(ns, a), b
			}
			names = append(names, v)
		}
	}
	for _, n := range names {
		for _, cl := range c.clusters {
			if cl.Obj != nil && cl.Obj.Name == n && (ns == "" || cl.NS == ns) {
				return cl.Obj
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------- a message without its variable parts

var (
	opsOpToken   = regexp.MustCompile("[^\\s\"'`=,;:()\\[\\]{}<>|]+")
	opsOpNumber  = regexp.MustCompile(`^[-+]?\d+(?:[.\-/]\d+)*(?:%|[KMGT]i?B?|B|bytes)?[.+]?$`)
	opsOpLasting = regexp.MustCompile(`^(?:\d+(?:\.\d+)?(?:ns|µs|us|ms|s|m|h|d))+\.?$`)
	opsOpHashed  = regexp.MustCompile(`-[a-z0-9]{8,10}-[a-z0-9]{5}$`)
	opsOpOrdinal = regexp.MustCompile(`-\d+$`)
	opsOpLong    = regexp.MustCompile(`\d{6,}`)
	opsOpHexID   = regexp.MustCompile(`^[0-9a-f]{12,}$`)
)

// opsOpClean takes the variable parts out of a message: times, ids, addresses, numbers, and the name of
// the object it is about. What belongs to a word stays: v1, rs0, s3, k8s.
func opsOpClean(s string, obj *opsRef) string {
	s = opdwTopology.ReplaceAllString(s, "${1}{…}")
	s = opdwStamp.ReplaceAllString(s, "<time>")
	s = opdwUUID.ReplaceAllString(s, "<id>")
	s = opdwAddr.ReplaceAllString(s, "<address>")
	s = opdwHex.ReplaceAllString(s, "<n>")
	if obj != nil && len(obj.Name) > 1 {
		s = opsOpName(s, obj.NS+"/"+obj.Name)
		s = opsOpName(s, obj.Name)
	}
	if len(s) > 4000 {
		s = strings.ToValidUTF8(s[:4000], "") + "…"
	}
	// <name>-pxc-0 is one word: the marks are kept out of the tokens' way.
	s = strings.NewReplacer("<name>", "\x01name\x02", "<time>", "\x01time\x02", "<id>", "\x01id\x02", "<address>", "\x01address\x02", "<n>", "\x01n\x02").Replace(s)
	s = opsOpToken.ReplaceAllStringFunc(s, func(t string) string {
		switch {
		case opsOpNumber.MatchString(t), opsOpLasting.MatchString(t):
			if strings.HasSuffix(t, ".") {
				return "\x01n\x02."
			}
			return "\x01n\x02"
		case opsOpHexID.MatchString(t):
			return "\x01id\x02"
		}
		if m := opsOpHashed.FindString(t); m != "" && strings.ContainsAny(m, "0123456789") {
			t = strings.TrimSuffix(t, m) + "-\x01id\x02"
		}
		t = opsOpOrdinal.ReplaceAllString(t, "-\x01n\x02")
		// "cluster1-pxc-0.cluster1-pxc.default.svc"
		if i := strings.IndexByte(t, '.'); i > 0 {
			t = opsOpOrdinal.ReplaceAllString(t[:i], "-\x01n\x02") + t[i:]
		}
		return opsOpLong.ReplaceAllString(t, "\x01n\x02")
	})
	s = strings.NewReplacer("\x01", "<", "\x02", ">").Replace(s)
	return strings.TrimSpace(opdwSpace.ReplaceAllString(s, " "))
}

// opsOpName replaces a name where it stands as a word, or begins one: cluster1-pxc is <name>-pxc.
func opsOpName(s, name string) string {
	var b strings.Builder
	word := func(c byte) bool {
		return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
	}
	for {
		i := strings.Index(s, name)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		j := i + len(name)
		if i > 0 && (word(s[i-1]) || s[i-1] == '-') || j < len(s) && word(s[j]) {
			b.WriteString(s[:j])
		} else {
			b.WriteString(s[:i] + "<name>")
		}
		s = s[j:]
	}
}

func opsOpHash(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:6])
}

// ---------------------------------------------------------------- the groups

func opsOpKey(l *opsOpLine) (key, message string) {
	if l.k != "" {
		return l.k, l.m
	}
	msg, err := opsOpClean(l.Msg, l.obj), opsOpClean(l.Err, l.obj)
	message = msg
	if err != "" && !strings.Contains(msg, err) {
		message = strings.TrimRight(msg, ": ") + ": " + err
	}
	kind := ""
	if l.obj != nil {
		kind = l.obj.Kind
	}
	l.k, l.m = l.Level+"|"+kind+"|"+message, message
	return l.k, l.m
}

type opsOpGroup struct {
	opsMsgGroup
	times []int64
	rids  map[string]bool
	vals  map[string]map[string]bool
	order []string
	last  *opsOpLine
	trace *opsOpLine
}

func opsOpGroupLines(c *opsCase, op *opsOperatorOne, lines []*opsOpLine) {
	groups := map[string]*opsOpGroup{}
	recent := map[string][]string{} // the passes of each object, in order
	for _, l := range lines {
		if l.ReconcileID != "" {
			k := l.Controller + "|" + opsOpRefKey(l.obj)
			if r := recent[k]; len(r) == 0 || r[len(r)-1] != l.ReconcileID {
				recent[k] = append(r, l.ReconcileID)
			}
		}
	}
	var order []*opsOpGroup
	for _, l := range lines {
		switch l.Level {
		case k8sLevelError:
			op.Errors++
		case k8sLevelWarn:
			op.Warnings++
		}
		key, msg := opsOpKey(l)
		sig := opsOpHash(key)
		id := opsOpHash(op.ID + "|" + key + "|" + opsOpRefKey(l.obj))
		g := groups[id]
		if g == nil {
			g = &opsOpGroup{opsMsgGroup: opsMsgGroup{ID: id, Sig: sig, Level: l.Level, Message: opdwCut(msg, 700), First: l.when, Obj: l.obj, Controller: l.Controller, Logger: l.Logger,
				Cluster: c.ClusterOf(l.obj), Bars: make([]int, opsOpBars)}, rids: map[string]bool{}, vals: map[string]map[string]bool{}}
			groups[id] = g
			order = append(order, g)
		}
		g.Count++
		g.Last, g.last = l.when, l
		if l.trace != "" || l.tail != "" {
			g.trace = l
		}
		if op.To > op.From && l.when > 0 {
			g.Bars[min(opsOpBars-1, max(0, int((l.when-op.From)*opsOpBars/(op.To-op.From))))]++
		}
		// Two lines of one pass are one time it happened.
		if l.ReconcileID == "" || !g.rids[l.ReconcileID] {
			g.rids[l.ReconcileID] = l.ReconcileID != ""
			g.times = append(g.times, l.when)
		}
		for _, f := range l.KV {
			if len(f.Value) > 120 || f.Value == "" || strings.HasPrefix(f.Value, "{") || f.Name == "err" || f.Name == "error" || f.Name == "version" {
				continue
			}
			v := g.vals[f.Name]
			if v == nil {
				if len(g.order) >= 8 {
					continue
				}
				v = map[string]bool{}
				g.vals[f.Name], g.order = v, append(g.order, f.Name)
			}
			if len(v) < 200 {
				v[f.Value] = true
			}
		}
	}
	for _, g := range order {
		p := opsPaceOf(g.times)
		g.Ongoing = p.Kind != "" && op.To > 0 && g.Last+max(3*p.Gap, 60000) >= op.To
		if l := recent[g.Controller+"|"+opsOpRefKey(g.Obj)]; g.Ongoing && len(l) > 2 && !slices.ContainsFunc(l[len(l)-3:], func(id string) bool { return g.rids[id] }) {
			g.Ongoing = false // the last passes for it say something else
		}
		if p.Gap >= 1000 || g.Level == k8sLevelError { // what a start writes in one burst does not come back
			g.Backoff = p.say(g.Ongoing)
		} else {
			g.Ongoing = false
		}
		if g.Ongoing {
			g.Since = g.times[0]
			for i := len(g.times) - 1; i > 0; i-- {
				if g.times[i]-g.times[i-1] > max(8*p.Gap, 60000) {
					g.Since = g.times[i]
					break
				}
			}
		}
		for _, name := range g.order {
			v := make([]string, 0, len(g.vals[name]))
			for x := range g.vals[name] {
				v = append(v, x)
			}
			sort.Strings(v)
			g.Values = append(g.Values, opsOpVar{Name: name, N: len(v), Values: v[:min(len(v), 5)]})
		}
		if g.trace != nil {
			g.Frame, g.Stack = opsOpTrace(g.trace)
		}
		raw, _, _ := strings.Cut(g.last.Raw, "\n")
		g.Sample = opdwCut(raw, 1500)
		op.lines[g.ID] = g.last.at
		if g.trace != nil && g.last.trace == "" && g.last.tail == "" {
			op.lines[g.ID] = g.trace.at
		}
	}
	rank := map[string]int{k8sLevelError: 0, k8sLevelWarn: 1, k8sLevelInfo: 2, k8sLevelDebug: 3}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if rank[a.Level] != rank[b.Level] {
			return rank[a.Level] < rank[b.Level]
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Last > b.Last
	})
	if len(order) > opsOpGroupMax {
		op.Left = len(order) - opsOpGroupMax
		order = order[:opsOpGroupMax]
	}
	op.Groups = make([]opsMsgGroup, 0, len(order))
	for _, g := range order {
		ct := op.cite(g.last, "", "The last of "+opsOpTimes(g.Count)+".")
		if g.Count == 1 {
			ct.Claim = "The line."
		}
		g.Cite = &ct
		op.Groups = append(op.Groups, g.opsMsgGroup)
	}
}

// cite cites a line of the operator's log. The same as opsCase.CiteLine, without masking a whole large
// log for it.
func (op *opsOperatorOne) cite(l *opsOpLine, mark, claim string) opsCite {
	all, n := op.text[l.at.file], l.at.line
	ct := opsCite{Claim: claim, File: l.at.file, At: l.when}
	if n < 1 || n > len(all) {
		return ct
	}
	from, to := max(1, n-2), min(len(all), n+2)
	more := 0 // between a place here and the line's number in the whole file
	for _, g := range op.unread {
		if g.file == l.at.file && g.at < n {
			more = g.to - g.at
			from = max(from, g.at+1)
		} else if g.file == l.at.file {
			to = min(to, g.at-1)
		}
	}
	ct.Line = n + more
	for i, t := range opsMaskLines(l.at.file, []byte(strings.Join(all[from-1:to], "\n"))) {
		if len(t) > 600 {
			t = opsAround(t, mark, 600)
		}
		x := opsLine{N: from + i + more, Text: t}
		if x.N == ct.Line {
			if x.Mark = mark; mark == "" || !strings.Contains(t, mark) {
				x.Mark = strings.TrimSpace(t)
			}
		}
		ct.Excerpt = append(ct.Excerpt, x)
	}
	return ct
}

func opsOpTimes(n int) string { return strconv.Itoa(n) + " " + plural(n, "line", "lines") }

func opsOpRefKey(r *opsRef) string {
	if r == nil {
		return ""
	}
	return r.Kind + "/" + r.NS + "/" + r.Name
}

// opsOpTrace is a stack trace folded to the first function of the operator's own, with the frames
// beneath: "function  file:line", the libraries' runs as one line.
func opsOpTrace(l *opsOpLine) (*opsFrame, []string) {
	trace := orDefault(l.trace, l.tail)
	var own *opsFrame
	if o := opdwOriginOf(trace); o.Func != "" {
		own = &opsFrame{Func: o.Func, File: o.File, Line: o.Line}
	}
	var out []string
	lib, above := 0, ""
	flush := func() {
		if lib > 0 {
			out = append(out, strconv.Itoa(lib)+" "+plural(lib, "call", "calls")+" inside libraries")
			lib = 0
		}
	}
	for _, s := range strings.Split(trace, "\n") {
		m := opdwPathLine.FindStringSubmatch(s)
		if m == nil {
			if above = strings.TrimSpace(s); above != "" && !opdwTraceLine(above) { // pkg/errors puts the words between the stacks
				flush()
				out = append(out, opdwCut(k8sMaskLine(above), 300))
				above = ""
			}
			continue
		}
		file := m[1]
		if strings.Contains(file, "pkg/mod/") || strings.HasPrefix(file, "/usr/local/go/") || strings.Contains(above, "sigs.k8s.io/controller-runtime/") || strings.HasPrefix(above, "runtime.") {
			lib++
			continue
		}
		flush()
		fn := opdwGenerics.ReplaceAllString(above, "")
		out = append(out, fn[strings.LastIndexByte(fn, '/')+1:]+"  "+opdwOwnRoot.ReplaceAllString(file, "")+":"+m[2])
		if len(out) >= 60 {
			break
		}
	}
	flush()
	return own, out
}

// ---------------------------------------------------------------- put together

func opsOperatorOf(c *opsCase) *opsOperatorView {
	v := &opsOperatorView{Operators: []opsOperatorOne{}, Unserved: []opsOpUnserved{}}
	ops := opsOpPods(c)
	for _, op := range ops {
		op.Files, op.Groups, op.Passes, op.Health, op.Owns = []string{}, []opsMsgGroup{}, []opsPassSeries{}, []opsFact{}, []opsOpOwned{}
		var lines []*opsOpLine
		if op.Obj != nil {
			op.Files = opsSome(opsOpFiles(c, op.Obj.NS, op.Obj.Name))
			lines, op.Lines = opsOpRead(c, op, op.Files)
		}
		for _, l := range lines {
			l.obj = opsOpObjOf(c, l)
		}
		if len(lines) > 0 {
			op.From, op.To = lines[0].when, max(lines[len(lines)-1].when, c.At.UnixMilli())
		}
		op.Version = opsOpVersion(c, op, lines)
		opsOpGroupLines(c, op, lines)
		opsOpPasses(c, op, lines)
		opsOpWatch(c, op, lines)
		opsOpHealth(c, op, lines)
		op.Code = opsOpReleaseOf(op, lines)
	}
	opsOpOwners(c, v, ops)
	for _, op := range ops {
		opsOpJudge(c, op, ops)
		v.Operators = append(v.Operators, *op)
	}
	if len(ops) == 0 {
		v.Note = "There is no operator in this capture: neither its Deployment nor its log. If it runs in another namespace, that one was not captured."
	}
	return v
}

var opsOpSemver = regexp.MustCompile(`\d+\.\d+\.\d+`)

// opsOpVersion is the release: the image's tag, or what the operator says as it starts.
func opsOpVersion(c *opsCase, op *opsOperatorOne, lines []*opsOpLine) string {
	for _, r := range []*opsRef{op.Obj, op.Deploy} {
		o := c.ByRef(r)
		if o == nil {
			continue
		}
		cts := append(opsList(o.Get("spec.containers")), opsList(o.Get("spec.template.spec.containers"))...)
		for _, ct := range cts {
			img, tag := splitImage(opsText1(ct["image"]))
			if n := path.Base(img); len(cts) == 1 || opsOpKindOf(n) != "" || strings.Contains(opsText1(ct["name"]), "operator") || opsText1(ct["name"]) == "manager" {
				if v := opsOpSemver.FindString(tag); v != "" {
					return v
				}
				if tag != "" {
					return tag
				}
			}
		}
	}
	said := ""
	for _, l := range lines {
		for _, f := range l.KV {
			if f.Name == "gitBranch" || f.Name == "version" && (strings.Contains(l.Msg, "Starting CloudNativePG") || op.Kind == "pgo") {
				if v := opsOpSemver.FindString(strings.ReplaceAll(f.Value, "release-", "") + " " + strings.ReplaceAll(strings.TrimPrefix(f.Value, "release-"), "-", ".")); v != "" {
					said = v
				}
			}
		}
		if said != "" {
			break
		}
	}
	return said
}

// opsOperatorFor is the view for one cluster: what is about another one is left out.
func opsOperatorFor(c *opsCase, v *opsOperatorView, pick string) *opsOperatorView {
	out := *v
	out.Operators = make([]opsOperatorOne, 0, len(v.Operators))
	for _, op := range v.Operators {
		op.Groups = opsPicked(op.Groups, pick, func(g opsMsgGroup) string { return g.Cluster })
		op.Passes = opsPicked(op.Passes, pick, func(p opsPassSeries) string { return p.Cluster })
		op.Owns = opsPicked(op.Owns, pick, func(o opsOpOwned) string { return o.Cluster })
		op.Failing, op.Waiting = opsOpFailing(op.Passes), opsOpWaiting(c, op.Groups)
		out.Operators = append(out.Operators, op)
	}
	out.Unserved = opsPicked(v.Unserved, pick, func(o opsOpUnserved) string { return o.Cluster })
	return &out
}

func (a *App) handleOpsOperator(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	v := opsOperatorFor(c, c.OperatorView(), c.opsPick(r))
	opsOpHave(v)
	writeJSON(w, http.StatusOK, v)
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/operator", Group: gOpSum, Handler: m((*App).handleOpsOperator),
			Summary: "The operators of a capture: their messages grouped with a rate over time, their passes, their own health, what each manages, and the resources none of them looks after. ?src=, ?cluster=."},
		apiRoute{Method: "GET", Path: "/api/opsummary/operator/code", Group: gOpSum, Handler: m((*App).handleOpsOperatorCode),
			Summary: "The statement that writes a message of the operator, with the lines around it, from the source of its release: ?src=, ?group=. The release is fetched from GitHub the first time and kept."})
}
