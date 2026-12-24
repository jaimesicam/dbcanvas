package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// opsdb.go: the database's own view, one per cluster. Each engine's file says who its members are and
// what state they gave themselves; opsjoin.go lays that beside what Kubernetes says.

func init() {
	opsDBEngines["pxc"], opsDBEngines["ps"] = opsDBPXC, opsDBPS
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/database", Group: gOpSum, Handler: m((*App).handleOpsDatabase),
		Summary: "What the databases of a capture say about themselves: members, groups, Kubernetes' view beside the database's, and how to recover. ?src=dump:<id>, ?cluster=."})
}

func (a *App) handleOpsDatabase(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"views": opsPicked(c.DB(), c.opsPick(r), func(v *opsDBView) string { return v.Cluster })})
}

func opsDBOf(c *opsCase) []*opsDBView {
	out := []*opsDBView{}
	for i := range c.clusters {
		cl := &c.clusters[i]
		eng := opsDBEngine(c, cl)
		of := opsDBEngines[eng]
		if eng == "everest" {
			of = opsDBEverest
		}
		if of == nil {
			continue
		}
		v := of(c, cl)
		if v == nil {
			continue
		}
		v.Cluster = cl.ID
		if v.Engine == "" {
			v.Engine = cl.Engine
		}
		if v.Title == "" {
			v.Title = cl.Label
		}
		opsDBLostNodes(c, cl, v)
		joins, checks := opsJoinsOf(c, cl, v)
		v.Joins, v.Checks = append(v.Joins, joins...), append(v.Checks, checks...)
		// The database can be well and still have something to say beside Kubernetes' view.
		for _, j := range v.Joins {
			if v.Tone == "good" && (j.Tone == "bad" || j.Tone == "warn") {
				v.Tone = "warn"
			}
		}
		opsDBWhole(v)
		out = append(out, v)
	}
	return out
}

// opsDBLostNodes says of a member nobody could ask that its node is gone, which is why.
func opsDBLostNodes(c *opsCase, cl *opsCluster, v *opsDBView) {
	for i := range v.Members {
		m := &v.Members[i]
		if !strings.EqualFold(m.State, "not known") && !strings.EqualFold(m.State, "unknown") {
			continue
		}
		p := c.Obj("Pod", cl.NS, m.Name)
		if p == nil {
			continue
		}
		name := p.Str("spec.nodeName")
		n := c.Obj("Node", "", name)
		if n == nil {
			continue
		}
		at := "status.conditions[type=Ready].status"
		if st := n.Str(at); st == "" || st == "True" {
			continue
		}
		v.Lead = strings.Replace(v.Lead, opsStateClause(m.Name, "Not known"), m.Name+" is on node "+name+", which is not Ready", 1)
		m.State, m.Tone, m.How = "Node lost", "bad", "its node "+name+" is not Ready, so nobody could ask it"
		m.Cites = append(m.Cites, c.Cite(p, "spec.nodeName", m.Name+" is on node "+name), c.Cite(n, at, "the node is not Ready"))
	}
}

// opsDBWhole leaves nothing null where the page expects a list.
func opsDBWhole(v *opsDBView) {
	v.Members = opsSome(v.Members)
	for i := range v.Joins {
		v.Joins[i].Cites = opsSome(v.Joins[i].Cites)
	}
	if v.Recover != nil {
		v.Recover.Steps = opsSome(v.Recover.Steps)
	}
	if v.Tone == "" {
		v.Tone = "none"
	}
}

// opsDBEngine is the cluster's engine; for a namespace whose custom resource is not in the capture,
// what its pods' labels say.
func opsDBEngine(c *opsCase, cl *opsCluster) string {
	if cl.Engine != "" {
		return cl.Engine
	}
	for _, p := range opsDBPods(c, cl) {
		switch p.kind {
		case "pxc":
			return "pxc"
		case "mysql":
			return "ps"
		case "mongo", "config":
			return "psmdb"
		case "pg":
			return "pg"
		}
	}
	return ""
}

// opsDBPod is a pod of a database cluster, with what its labels say.
type opsDBPod struct {
	*opsObj
	k8sDBPod
}

// opsDBPods are the pods of a cluster, databases and what stands in front of them, by name.
func opsDBPods(c *opsCase, cl *opsCluster) (out []opsDBPod) {
	name := ""
	if cl.Obj != nil {
		name = cl.Obj.Name
	}
	for _, dc := range c.Moment.dbClusters() {
		if dc.ns != cl.NS || name != "" && dc.name != name {
			continue
		}
		for _, p := range dc.pods {
			if o := c.byUID[k8sUID(p.it)]; o != nil {
				out = append(out, opsDBPod{o, p})
			}
		}
	}
	return out
}

// opsDBContainer is the container of a pod that runs the database.
func opsDBContainer(o *opsObj) string {
	names := map[string]bool{}
	for _, ct := range opsList(o.Get("spec.containers")) {
		names[opsText1(ct["name"])] = true
	}
	for _, n := range []string{"pxc", "mysql", "mongod", "mongos", "database", "postgres"} {
		if names[n] {
			return n
		}
	}
	return ""
}

// opsContState is a container's state as Kubernetes has it.
type opsContState struct {
	Running  bool
	Ready    bool
	Started  int64  // when the running one began, ms
	Why      string // why it does not run: CrashLoopBackOff, OOMKilled …
	Restarts int
	Last     string // why the one before it ended
	LastEnd  int64
	Known    bool // the kubelet has reported it
}

func opsContStateOf(o *opsObj, name string) (s opsContState) {
	p := "status.containerStatuses[name=" + name + "]."
	if o.Get("status.containerStatuses[name="+name+"]") == nil {
		return s
	}
	s.Known = true
	s.Ready = o.Str(p+"ready") == "true"
	s.Running = o.Get(p+"state.running") != nil
	s.Started = opsMS(o.Str(p + "state.running.startedAt"))
	s.Why = firstNonEmpty(o.Str(p+"state.waiting.reason"), o.Str(p+"state.terminated.reason"))
	n, _ := o.Num(p + "restartCount")
	s.Restarts = int(n)
	s.Last, s.LastEnd = o.Str(p+"lastState.terminated.reason"), opsMS(o.Str(p+"lastState.terminated.finishedAt"))
	return s
}

// opsPodWord is Kubernetes' word for a pod: "Running, ready", "Pending: Unschedulable".
func opsPodWord(o *opsObj) string {
	phase := orDefault(o.Str("status.phase"), "Unknown")
	if o.Metadata.DeletionTimestamp != "" {
		return "Terminating"
	}
	if phase == "Running" {
		if k8sPodReady(o.k3dRawItem) {
			return "Running, ready"
		}
		if ct := opsDBContainer(o); ct != "" {
			if s := opsContStateOf(o, ct); s.Known && !s.Running && s.Why != "" {
				return "Running, not ready: " + s.Why
			}
		}
		return "Running, not ready"
	}
	why := firstNonEmpty(o.Str("status.reason"), o.Str("status.conditions[type=PodScheduled].reason"))
	if ct := opsDBContainer(o); why == "" && ct != "" {
		why = opsContStateOf(o, ct).Why
	}
	if why != "" {
		return phase + ": " + why
	}
	return phase
}

// ---------------------------------------------------------------- logs, read line by line

// opsDBLine is one line of a pod's log: its number in the file, when it was written (or the last time
// above it, for a line with none), and its text, out of the log collector's JSON when it was in it.
type opsDBLine struct {
	file string
	n    int
	at   int64
	text string
}

// opsDBScan hands over the lines of a file that contain one of the words, in order.
func opsDBScan(c *opsCase, file string, words []string, fn func(l opsDBLine)) {
	data := c.Files[file]
	want := make([][]byte, len(words))
	for i, w := range words {
		want[i] = []byte(w)
	}
	var stamp []byte
	for n := 1; len(data) > 0; n++ {
		var l []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			l, data = data[:i], data[i+1:]
		} else {
			l, data = data, nil
		}
		wrapped := bytes.HasPrefix(l, []byte(`{"log":"`))
		body := l
		if wrapped {
			// The collector's sidecar repeats other files too: a backup's log is not the server's.
			if bytes.Contains(l, []byte("innobackup")) || bytes.Contains(l, []byte("post.processing")) {
				continue
			}
			body = l[len(`{"log":"`):]
		}
		if len(body) > 20 && body[0] == '2' && body[4] == '-' && body[10] == 'T' {
			stamp = body
		}
		hit := false
		for _, w := range want {
			if bytes.Contains(body, w) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		text := string(bytes.TrimRight(body, "\r"))
		if wrapped {
			var j struct {
				Log string `json:"log"`
			}
			if json.Unmarshal(l, &j) == nil {
				text = strings.TrimRight(j.Log, "\n")
			}
		}
		fn(opsDBLine{file: file, n: n, at: opsStamp(stamp), text: text})
	}
}

// opsStamp reads the time a log line begins with, 0 when it is none.
func opsStamp(b []byte) int64 {
	for i, ch := range b {
		if ch == ' ' || ch == '\t' {
			b = b[:i]
			break
		}
		if i > 40 {
			return 0
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, string(b)); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// CiteDB cites a line of a log the scan gave.
func (c *opsCase) citeDB(l opsDBLine, mark, claim string) opsCite {
	ct := c.CiteLine(l.file, l.n, mark, claim)
	ct.At = l.at
	return ct
}

// opsMyLogs are a pod's log files that can hold the server's records and what its entrypoint printed.
// server is the file with the server's own log.
func opsMyLogs(c *opsCase, o *opsObj, container string) (server string, stdout string) {
	dir := o.Metadata.Namespace + "/" + o.Metadata.Name + "/"
	for _, n := range []string{container + ".log", "logs.txt"} {
		if len(c.Files[dir+n]) > 0 {
			stdout = dir + n
			break
		}
	}
	for _, n := range []string{"var/lib/mysql/mysqld-error.log", "var/lib/mysql/log/mysqld-error.log", "mysqld-error.log"} {
		if len(c.Files[dir+n]) > 0 {
			return dir + n, stdout
		}
	}
	// The log collector's container repeats the server's log; without it, the server writes to its own.
	if n := dir + "logs.log"; bytes.Contains(c.Files[n], []byte("mysqld-error.log")) {
		return n, stdout
	}
	return stdout, stdout
}

// opsMySQLSummary is the pt-mysql-summary report of a pod, "" for none. The collector reaches the
// members through one forwarded port, so the report in a member's folder can be another member's: the
// host it names decides.
func opsMySQLSummary(c *opsCase, o *opsObj) string {
	ns := o.Metadata.Namespace
	by := opsMemo(c, "mysqlsummaries "+ns, func() map[string]string {
		out := map[string]string{}
		for _, file := range sortedFileNames(c.Files) {
			p := strings.Split(file, "/")
			if len(p) != 3 || p[0] != ns || p[2] != "summary.txt" {
				continue
			}
			_, host := opsSummaryLine(c, file, "Report On Port", "Hostname")
			if host, _, _ = strings.Cut(host, "."); host != "" && (out[host] == "" || host == p[1]) {
				out[host] = file
			}
		}
		return out
	})
	return by[o.Metadata.Name]
}

// ---------------------------------------------------------------- small words

func opsDBUTC(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2 Jan 15:04") + " UTC"
}

func opsDBName(cl *opsCluster) string {
	if cl.Obj != nil {
		return cl.Obj.Name
	}
	return "in " + cl.NS
}

// opsLogBegins is the time of a log's first record.
func opsLogBegins(c *opsCase, file string) (at int64) {
	data := c.Files[file]
	for i := 0; i < 50 && len(data) > 0 && at == 0; i++ {
		l, rest, _ := bytes.Cut(data, []byte("\n"))
		at, data = opsStamp(bytes.TrimPrefix(l, []byte(`{"log":"`))), rest
	}
	return at
}

// opsStateClause says a member's state inside a sentence.
func opsStateClause(name, state string) string {
	switch state {
	case "Not started":
		return name + " has not started"
	case "Not known":
		return "the capture does not say how " + name + " is"
	case "Replication stopped":
		return "replication has stopped on " + name
	case "No majority":
		return name + " cannot reach a majority"
	case "Waiting to be started":
		return name + " waits to be started"
	}
	if state == strings.ToUpper(state) {
		return name + " is " + state
	}
	return name + " is " + opsDBLower(state)
}

func opsMany(n int, one, many string) string { return fmt.Sprintf("%d %s", n, plural(n, one, many)) }

// opsShellNames are names for a shell loop: only what a Kubernetes name may hold.
func opsShellNames(names []string) string { return strings.Join(names, " ") }

// opsCROf is the resource's kind as kubectl's short name, and its name: "pxc cluster1".
func opsCROf(c *opsCase, cl *opsCluster, kinds ...string) *opsObj {
	if cl.Obj == nil {
		return nil
	}
	if o := c.ByRef(cl.Obj); o != nil {
		for _, k := range kinds {
			if strings.EqualFold(o.Kind, k) {
				return o
			}
		}
	}
	for _, k := range kinds { // beneath an OpenEverest DatabaseCluster, with the same name
		if o := c.Obj(k, cl.NS, cl.Obj.Name); o != nil {
			return o
		}
	}
	return nil
}
