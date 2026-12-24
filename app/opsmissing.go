package main

import (
	"bytes"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsmissing.go: what the capture cannot tell, what that costs the reading, and the command that
// would tell it; the collector's own errors, each with what it cost; the coverage line; and the
// request for whoever runs the cluster.
//
// Every row is decided from what this capture lacks. A newer collector writes Services, a supplement
// taken by DBCanvas (dbcanvas-extra/) holds previous logs and field managers: their rows are then gone.

// accExtra is what DBCanvas wrote beside the collector's files, nil when it did not take the capture.
func (c *opsCase) accExtra() *opsExtra {
	return opsMemo(c, "extra", func() *opsExtra { return opsExtraOf(c.Files) })
}

// opsAccSh puts a name into a command. Names come from somebody's archive: what a shell would read as
// more than a name is quoted.
var opsAccShPlain = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/=-]*$`)

func opsAccSh(s string) string {
	if opsAccShPlain.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// opsAccShPath quotes a path the same way; a path may begin with a slash.
func opsAccShPath(s string) string {
	if strings.HasPrefix(s, "/") && opsAccShPlain.MatchString(strings.TrimPrefix(s, "/")) {
		return s
	}
	return opsAccSh(s)
}

// ---------------------------------------------------------------- the collector's errors

// opsAccColErr is one entry of errors.txt, read.
type opsAccColErr struct {
	Kind      string // tunnel | summary | copy | log | list | absent | other
	NS, Pod   string
	Container string
	File      string // copy, absent: the file it wanted
	Resource  string // list
	Reason    string // in words
	Text      string // the entry's first line, masked
}

var (
	opsAccErrLogrus  = regexp.MustCompile(`^time=\S+ level=`)
	opsAccErrCopy    = regexp.MustCompile(`cp (\S+?):(\S+)`)
	opsAccErrNoFile  = regexp.MustCompile(`tar: (\S+?): Cannot stat`)
	opsAccErrNS      = regexp.MustCompile(`(?:--namespace[ =]|-n )(\S+)`)
	opsAccErrC       = regexp.MustCompile(`-c (\S+)`)
	opsAccErrCannot  = regexp.MustCompile(`cannot (?:list|get) resource "([^"]+)"`)
	opsAccErrPodName = regexp.MustCompile(`(?i)pod[s]?[ /"\\]+([a-z0-9][a-z0-9.-]*[a-z0-9])`)
	opsAccErrForward = regexp.MustCompile(`(?i)port.?forward`)
	opsAccErrFor     = regexp.MustCompile(`for ([a-z0-9-]+)/([a-z0-9][a-z0-9.-]*[a-z0-9])`)
	opsAccErrStderr  = regexp.MustCompile(`(?s)stderr: (.*)`)
)

// opsAccErrorBlocks splits errors.txt into its entries. Up to percona-toolkit 3.6 an entry is the kubectl
// command and what it answered, which can hold blank lines; from 3.7 on it is a logrus line and what follows.
func opsAccErrorBlocks(data []byte) (out []string) {
	var cur []string
	flush := func() {
		if s := strings.TrimSpace(strings.Join(cur, "\n")); s != "" {
			out = append(out, s)
		}
		cur = nil
	}
	blank := true
	// A summary tool of the old collector writes logrus lines too, inside an entry.
	newer := opsAccErrLogrus.Match(bytes.TrimLeft(data, " \r\n"))
	for _, l := range strings.Split(strings.ReplaceAll(string(data), "\r", ""), "\n") {
		if newer && opsAccErrLogrus.MatchString(l) || !newer && blank && strings.HasPrefix(l, "kubectl ") {
			flush()
		}
		blank = strings.TrimSpace(l) == ""
		cur = append(cur, l)
	}
	flush()
	return out
}

func opsAccReadErr(block string) opsAccColErr {
	head, body, _ := strings.Cut(block, "\n")
	e := opsAccColErr{Kind: "other", Reason: opsAccErrReason(block), Text: whyCut(k8sMaskText(head), 200)}
	if m := opsAccErrNS.FindStringSubmatch(head); m != nil {
		e.NS = strings.Trim(m[1], `"'`)
	}
	f := strings.Fields(head)
	low := strings.ToLower(block)
	switch {
	case strings.Contains(head, "port-forward") || opsAccErrLogrus.MatchString(head) && opsAccErrForward.MatchString(head):
		e.Kind, e.Reason = "tunnel", strings.TrimSpace(strings.SplitN(body, "\n", 2)[0])
		if strings.Contains(low, "lost connection") {
			e.Reason = "lost"
		}
	case opsAccErrCannot.MatchString(block):
		e.Kind, e.Resource = "list", opsAccErrCannot.FindStringSubmatch(block)[1]
	case opsAccErrLogrus.MatchString(head):
		if m := opsAccErrPodName.FindStringSubmatch(head); m != nil && strings.Contains(m[1], "-") {
			e.Pod = m[1]
		}
		if m := opsAccErrFor.FindStringSubmatch(head); m != nil {
			e.NS, e.Pod = m[1], m[2]
		}
		switch {
		case opsAccErrNoFile.MatchString(block):
			e.Kind, e.File = "absent", opsAccErrNoFile.FindStringSubmatch(block)[1]
		case strings.Contains(low, "summary"):
			e.Kind = "summary"
		case strings.Contains(low, "log") && e.Pod != "" && !strings.Contains(low, "streaming files"):
			e.Kind = "log"
		}
	case len(f) < 3:
	case strings.Contains(head, " cp "):
		if m := opsAccErrCopy.FindStringSubmatch(head); m != nil {
			e.Kind, e.Pod, e.File = "copy", m[1], strings.TrimPrefix(m[2], "/")
			if strings.Contains(e.Pod, "/") {
				e.NS, e.Pod, _ = strings.Cut(e.Pod, "/")
			}
		}
		if m := opsAccErrC.FindStringSubmatch(head); m != nil {
			e.Container = m[1]
		}
	case f[1] == "logs":
		e.Kind, e.Pod = "log", f[2]
	case f[1] == "get":
		e.Kind, e.Resource = "list", f[2]
	case len(f) == 3 && !strings.HasPrefix(f[2], "-"):
		e.Kind, e.Pod = "summary", f[2] // "kubectl pxc cluster1-pxc-0"
	}
	return e
}

// opsAccErrReason says in words why the collector failed.
func opsAccErrReason(block string) string {
	low := strings.ToLower(block)
	for _, r := range []struct{ has, say string }{
		{"access denied", "the database refused the login the collector used"},
		{"authentication failed", "the database refused the login the collector used"},
		{"quiesce mode", "the database was shutting down at that moment"},
		{"podinitializing", "the pod was still starting"}, {"containercreating", "the pod was still starting"},
		{"is not valid for pod", "the collector looked in a container this pod does not have"},
		{"forbidden", "the kubeconfig that was used is not allowed to read it"},
		{"cannot stat", "there is no such file in the pod"}, {"no such file", "there is no such file in the pod"},
		{"executable file not found", "the tool it runs is not in the pod's image"},
		{"trying and failing to pull image", "the container never started: its image could not be pulled"},
		{"lost connection to server", "the server closed the connection before it answered"},
		{"can't connect to server", "nothing answered: the server was not up, or the way to it was gone"},
		{"server selection", "the database did not answer"}, {"connection refused", "nothing answered at the address"},
		{"deadline exceeded", "it took longer than the collector waits"}, {"timed out", "it took longer than the collector waits"}, {"timeout", "it took longer than the collector waits"},
		{"the server doesn't have a resource type", "this cluster has no such kind of object"},
		{"not found", "it was gone, or never there"},
	} {
		if strings.Contains(low, r.has) {
			return r.say
		}
	}
	s := block
	if m := opsAccErrStderr.FindStringSubmatch(block); m != nil {
		s = m[1]
	} else if _, rest, ok := strings.Cut(block, "\n"); ok {
		s = rest
	}
	s = strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), "\n", 2)[0])
	if s == "" {
		return "it did not say why"
	}
	return "it said: " + whyCut(k8sMaskText(s), 140)
}

func (c *opsCase) accErrors() []opsAccColErr {
	return opsMemo(c, "collerrs", func() (out []opsAccColErr) {
		for _, b := range opsAccErrorBlocks(c.Files["errors.txt"]) {
			e := opsAccReadErr(b)
			if e.NS == "" && e.Pod != "" { // "kubectl pxc POD" does not say where
				for _, o := range c.Kind("Pod") {
					if o.Metadata.Name == e.Pod {
						e.NS = o.Metadata.Namespace
					}
				}
			}
			out = append(out, e)
		}
		return out
	})
}

// opsAccErrorCosts is the collector's own errors, those of one sort together, each with what it cost.
// What cost nothing says so, and comes last.
func opsAccErrorCosts(c *opsCase) (out []opsAsk) {
	type group struct {
		opsAccColErr
		n     int
		files []string
		pods  []*opsObj
		names []string
		lost  bool
	}
	noSummary := []string{}
	for _, o := range opsAccMemberPods(c, "all") {
		if !opsAccHasSummary(c, o) {
			noSummary = append(noSummary, o.Metadata.Name)
		}
	}
	by, order := map[string]*group{}, []string{}
	for _, e := range c.accErrors() {
		var pod *opsObj
		if e.Pod != "" {
			pod = c.Obj("Pod", e.NS, e.Pod)
		}
		k := e.Kind
		switch e.Kind {
		case "summary", "log":
			k += "/" + e.Reason
			if pod != nil && (e.Kind == "summary" && opsAccHasSummary(c, pod) || e.Kind == "log" && opsAccHasLog(c, e.NS, e.Pod)) {
				k += "/partly"
				e.Container = "partly"
			}
		case "copy":
			if opsAccHasPodFile(c, e.NS, e.Pod, path.Base(e.File)) {
				k, e.Kind = "had", "had"
			} else if k += "/" + e.Reason; pod != nil && !opsAccDBRan(pod) {
				k, e.Kind = "never", "never"
			}
		case "list":
			k += "/" + e.Resource
		case "other":
			k += "/" + e.Text
		}
		g := by[k]
		if g == nil {
			g = &group{opsAccColErr: e}
			by[k] = g
			order = append(order, k)
		}
		g.n++
		g.lost = g.lost || e.Kind == "tunnel" && e.Reason == "lost"
		if f := path.Base(e.File); e.File != "" && !slices.Contains(g.files, f) {
			g.files = append(g.files, f)
		}
		if e.Pod != "" && !slices.Contains(g.names, e.Pod) {
			g.names = append(g.names, e.Pod)
			if pod != nil {
				g.pods = append(g.pods, pod)
			}
		}
	}
	var free []opsAsk
	for _, k := range order {
		g := by[k]
		who := opsAccSomeOf(g.names, 3)
		if who == "" {
			who = "a pod it does not name"
		}
		cmds := func(of func(*opsObj) string) string {
			var l []string
			for i, o := range g.pods {
				if x := of(o); x != "" && i < 3 {
					l = append(l, x)
				}
			}
			return strings.Join(l, "\n")
		}
		partly := g.Container == "partly"
		switch g.Kind {
		case "tunnel":
			a := opsAsk{What: fmt.Sprintf("%d %s about its own tunnels", g.n, plural(g.n, "message", "messages")),
				Why: "the collector opens a port-forward for a summary, stops it, and notes that as an error", Cost: "nothing"}
			if g.lost {
				a.Why = "the collector reads a summary through a port-forward, and it broke when the pod at its other end stopped"
			}
			if len(noSummary) > 0 {
				a.Cost = "nothing by itself, though the summary of " + opsAccSomeOf(noSummary, 2) + " is missing and may have been lost this way"
			}
			free = append(free, a)
		case "summary":
			a := opsAsk{What: "The database summary of " + who, Why: g.Reason, Cost: "the server's settings and status as it reports them itself", Cmd: cmds(opsAccStatusCmd)}
			if partly {
				a.What, a.Cost = "Part of the database summary of "+who, "the section that failed; the rest of the summary is in the capture"
			}
			out = append(out, a)
		case "log":
			a := opsAsk{What: "The logs of " + who, Why: g.Reason, Cost: "what " + plural(len(g.names), "it", "they") + " wrote, and so the error itself if something was failing",
				Cmd: cmds(func(o *opsObj) string { return opsAccLogsCmd(o.Metadata.Namespace, o.Metadata.Name) })}
			if strings.Contains(g.Reason, "never started") {
				a.Cost, a.Cmd = "nothing: a container that never started has written no log", ""
				free = append(free, a)
				continue
			}
			if partly {
				a.What, a.Cost = "Part of the logs of "+who, "the output of the containers that had not started yet"
			}
			out = append(out, a)
		case "had":
			free = append(free, opsAsk{What: "Files of " + who, Why: g.Reason, Cost: "nothing: they are in the capture from another container"})
		case "never":
			free = append(free, opsAsk{What: "Files of " + who, Why: "the database in it had not started", Cost: "nothing: there was no file to read yet"})
		case "copy":
			// Of a list of files, the ones that tell something.
			tell := []string{}
			for _, f := range g.files {
				if opsAccFilesCost([]string{f}) != "" {
					tell = append(tell, f)
				}
			}
			a := opsAsk{What: opsAccUpper(opsAccSomeOf(tell, 4), tell...) + " of " + who, Why: g.Reason, Cost: opsAccFilesCost(tell), Cmd: cmds(func(o *opsObj) string { return opsAccFilesCmd(o, tell) })}
			if len(tell) == 0 {
				a.What, a.Cost, a.Cmd = "Files of "+who+": "+opsAccSomeOf(g.files, 4), "little: they describe how the member was set up", ""
				free = append(free, a)
				continue
			}
			out = append(out, a)
		case "absent":
			a := opsAsk{What: opsAccSomeOf(g.files, 4), Why: g.Reason, Cost: opsAccFilesCost(g.files)}
			if a.Cost == "" {
				a.Cost = "nothing: a member has them only after it was copied from another one, or restored"
				free = append(free, a)
				continue
			}
			out = append(out, a)
		case "list":
			a := opsAsk{What: "The " + g.Resource, Why: g.Reason, Cost: opsAccListCost(g.Resource), Cmd: "kubectl get " + opsAccSh(g.Resource) + " --all-namespaces -o yaml"}
			if k8sClusterScoped[k3dResourceKind(g.Resource+".yaml")] {
				a.Cmd = "kubectl get " + opsAccSh(g.Resource) + " -o yaml"
			}
			if strings.Contains(g.Reason, "no such kind") {
				a.Cost, a.Cmd = "nothing", ""
				free = append(free, a)
				continue
			}
			out = append(out, a)
		default:
			a := opsAsk{What: "One step of the collector: " + g.Text, Why: g.Reason, Cost: "whatever that step would have written; the message does not say what"}
			if g.n > 1 {
				a.What = fmt.Sprintf("%d steps of the collector: %s", g.n, g.Text)
			}
			out = append(out, a)
		}
	}
	return append(out, free...)
}

// opsAccFilesCost is what is lost with files copied off a database's disk, "" for ones nobody needs.
func opsAccFilesCost(files []string) string {
	var l []string
	add := func(s string) {
		if !slices.Contains(l, s) {
			l = append(l, s)
		}
	}
	for _, f := range files {
		switch {
		case f == "mysqld-error.log":
			add("the server's own error log")
		case f == "grastate.dat" || f == "gvwstate.dat":
			add("the member's Galera position, which decides where to start a stopped cluster from")
		case strings.Contains(f, "backup.log") && !strings.HasPrefix(f, "innobackup"):
			add("the log of its backups")
		}
	}
	return opsAccAnd(l)
}

func opsAccListCost(resource string) string {
	switch strings.TrimSuffix(resource, "s") {
	case "node":
		return "whether a node was in trouble, and what the pods had room for"
	case "event":
		return "why pods were not scheduled, pulled or kept alive"
	case "secret":
		return "whether the Secrets the cluster names exist"
	case "persistentvolume", "storageclasse", "storageclass", "persistentvolumeclaim":
		return "why a volume did not bind, and whether it can grow"
	case "pod":
		return "the state of every pod"
	}
	return "everything about them"
}

// ---------------------------------------------------------------- what is in the capture

func opsAccHasPodFile(c *opsCase, ns, pod, base string) bool {
	for f := range c.Files {
		if strings.HasPrefix(f, ns+"/"+pod+"/") && path.Base(f) == base {
			return true
		}
	}
	return false
}

func opsAccHasLog(c *opsCase, ns, pod string) bool { return len(opPodLogs(c.Files, ns, pod)) > 0 }

// opsAccHasSummary: the database's summary is there. A summary that failed leaves a file with the error in it.
func opsAccHasSummary(c *opsCase, o *opsObj) bool {
	d := bytes.TrimSpace(c.Files[o.Metadata.Namespace+"/"+o.Metadata.Name+"/summary.txt"])
	return len(d) > 0 && !(bytes.HasPrefix(d, []byte("stderr:")) && len(d) < 4000)
}

// opsAccMemberPods are the pods a database server runs in.
func opsAccMemberPods(c *opsCase, pick string) (out []*opsObj) {
	for _, o := range c.Kind("Pod") {
		if p, ok := k8sDBPodOf(o.k3dRawItem); ok && opsAccIsMember(p.kind) && opsIn(c.ClusterOf(o.Ref()), pick) {
			out = append(out, o)
		}
	}
	return out
}

// opsAccDBContainer is the container the database runs in.
func opsAccDBContainer(o *opsObj) string {
	for _, want := range []string{"pxc", "mysql", "mongod", "database", "postgres"} {
		for _, ct := range opsList(o.Get("spec.containers")) {
			if opsText1(ct["name"]) == want {
				return want
			}
		}
	}
	return ""
}

// opsAccContainers are the statuses of a pod's containers, init containers first.
func opsAccContainers(o *opsObj) []map[string]any {
	return append(opsList(o.Get("status.initContainerStatuses")), opsList(o.Get("status.containerStatuses"))...)
}

// opsAccRan: the container has started at least once, so it can have written something.
func opsAccRan(cs map[string]any) bool {
	for _, p := range []string{"state.running", "state.terminated", "lastState.terminated"} {
		if opsAt(cs, p) != nil {
			return true
		}
	}
	return false
}

// opsAccDBRan: the database's own container has started in this pod at least once.
func opsAccDBRan(o *opsObj) bool {
	ct := opsAccDBContainer(o)
	return slices.ContainsFunc(opsAccContainers(o), func(cs map[string]any) bool { return opsText1(cs["name"]) == ct && opsAccRan(cs) })
}

// opsAccComingUp: the pod is on a node and its containers are not all started for the first time.
func opsAccComingUp(o *opsObj) bool {
	for _, cs := range opsAccContainers(o) {
		if r := opsText1(opsAt(cs, "state.waiting.reason")); r == "PodInitializing" || r == "ContainerCreating" {
			return true
		}
	}
	return o.Str("status.phase") == "Pending" && o.Str("spec.nodeName") != "" && len(opsAccContainers(o)) == 0
}

// ---------------------------------------------------------------- commands

func opsAccLogsCmd(ns, pod string) string {
	return "kubectl logs " + opsAccSh(pod) + " -n " + opsAccSh(ns) + " --all-containers --prefix"
}

// opsAccStatusCmd asks a database about itself, by hand: it asks for the password and writes none down.
func opsAccStatusCmd(o *opsObj) string {
	ct := opsAccDBContainer(o)
	at := opsAccSh(o.Metadata.Name) + " -n " + opsAccSh(o.Metadata.Namespace) + " -c " + ct + " -- "
	switch ct {
	case "pxc":
		return "kubectl exec -it " + at + `mysql -uroot -p -e "SHOW GLOBAL STATUS LIKE 'wsrep%'; SHOW GLOBAL VARIABLES;"`
	case "mysql":
		return "kubectl exec -it " + at + `mysql -uroot -p -e "SELECT * FROM performance_schema.replication_group_members; SHOW REPLICA STATUS\G SHOW GLOBAL VARIABLES;"`
	case "mongod":
		return "kubectl exec -it " + at + `mongosh -u clusterMonitor -p --eval 'rs.status()'`
	case "database":
		return "kubectl exec " + at + "patronictl list"
	case "postgres":
		return "kubectl exec " + at + "psql -c 'SELECT * FROM pg_stat_replication'"
	}
	return "kubectl describe pod " + opsAccSh(o.Metadata.Name) + " -n " + opsAccSh(o.Metadata.Namespace)
}

func opsAccFilesCmd(o *opsObj, files []string) string {
	ct := opsAccDBContainer(o)
	var l []string
	for _, f := range files {
		if opsAccFilesCost([]string{f}) == "" || ct == "" {
			continue
		}
		read := "cat "
		if strings.HasSuffix(f, ".log") {
			read = "tail -n 5000 "
		}
		l = append(l, "kubectl exec "+opsAccSh(o.Metadata.Name)+" -n "+opsAccSh(o.Metadata.Namespace)+" -c "+ct+" -- "+read+opsAccShPath("/var/lib/mysql/"+f))
	}
	return strings.Join(l, "\n")
}

// opsAccCollectAgain is the collector's own command for the operator of this capture.
func opsAccCollectAgain(c *opsCase, pick string) string {
	res := "none"
	for _, cl := range c.Clusters() {
		if opsIn(cl.ID, pick) && cl.Obj != nil {
			res = k8sCollectResource(cl.Engine)
			break
		}
	}
	return "pt-k8s-debug-collector --resource " + res
}

// opsAccKindArg names a kind for kubectl without a doubt about whose it is: perconaxtradbcluster.pxc.percona.com.
func opsAccKindArg(o *opsObj) string {
	k := strings.ToLower(o.Kind)
	if g := k8sGroupOf(o.k3dRawItem); g != "" {
		return k + "." + g
	}
	return k
}

// ---------------------------------------------------------------- the rows

func opsMissingOf(c *opsCase) []opsAsk { return opsAccMissingFor(c, "all") }

func opsAccMissingFor(c *opsCase, pick string) []opsAsk {
	type row struct {
		rank int
		opsAsk
	}
	var rows []row
	add := func(rank int, a opsAsk) { rows = append(rows, row{rank, a}) }

	var spaces []string // the namespaces of what is read
	for _, cl := range c.Clusters() {
		if opsIn(cl.ID, pick) && !slices.Contains(spaces, cl.NS) {
			spaces = append(spaces, cl.NS)
		}
	}
	if len(spaces) == 0 {
		for _, ns := range c.Files.namespaces() {
			if !isSystemNamespace(ns) && len(c.Files.items(ns+"/pods.yaml")) > 0 {
				spaces = append(spaces, ns)
			}
		}
	}
	perNS := func(f string) string {
		var l []string
		for _, ns := range spaces {
			l = append(l, fmt.Sprintf(f, opsAccSh(ns)))
		}
		return strings.Join(l, "\n")
	}
	x := c.accExtra()

	// The custom resource itself.
	database := 0
	for _, cl := range c.Clusters() {
		if cl.Obj != nil {
			database++
		}
	}
	if deps := opsAccOperatorDeps(c, "all"); database == 0 && (len(deps) > 0 || len(c.M.Operators) > 0) {
		add(0, opsAsk{What: "The database's custom resource", Why: "The collector found none, or was not asked for this operator's kind.",
			Cost: "What was asked of the operator, and what it says about it", Cmd: "kubectl get crd -o name | grep -E 'percona|postgres|cnpg|everest'\npt-k8s-debug-collector --resource auto"})
	}

	opsAccMissingLogs(c, pick, func(rank int, a opsAsk) { add(rank, a) })

	if len(c.Kind("Node")) == 0 {
		why := "The collector did not write them."
		for _, e := range c.accErrors() {
			if e.Kind == "list" && strings.HasPrefix(e.Resource, "node") {
				why = "The collector could not list them: " + e.Reason + "."
			}
		}
		add(3, opsAsk{What: "The nodes", Why: why, Cost: "Whether a node was under pressure or not Ready, and what the pods had room for", Cmd: "kubectl get nodes -o yaml"})
	}

	// The database's own words.
	var mute []*opsObj
	why := "The collector could not run its summary there."
	for _, o := range opsAccMemberPods(c, pick) {
		if opsAccHasSummary(c, o) || opsAccComingUp(o) || !opsAccDBRan(o) {
			continue
		}
		mute = append(mute, o)
		for _, e := range c.accErrors() {
			if e.Kind == "summary" && e.Pod == o.Metadata.Name {
				why = "The collector could not get it: " + e.Reason + "."
			}
		}
	}
	if x != nil && x.Info.Options.NoSummaries {
		why = "The capture was taken without the database summaries."
	}
	if len(mute) > 0 {
		names, cmds := []string{}, []string{}
		for i, o := range mute {
			names = append(names, o.Metadata.Name)
			if i < 3 {
				cmds = append(cmds, opsAccStatusCmd(o))
			}
		}
		add(4, opsAsk{What: "What " + opsAccSomeOf(names, 3) + plural(len(names), " says", " say") + " about " + plural(len(names), "itself", "themselves"), Why: why,
			Cost: "The server's settings and its view of the cluster; only its pod and its log speak for it", Cmd: strings.Join(cmds, "\n")})
	}

	// Services and their endpoints.
	svc, eps := len(c.Kind("Service")) > 0, len(c.Kind("EndpointSlice", "Endpoints")) > 0
	if x != nil {
		read := len(spaces) > 0 && !slices.ContainsFunc(spaces, func(ns string) bool { return !x.Read(opsStepServices, ns) })
		svc, eps = svc || read || len(x.Services) > 0, eps || read || len(x.Slices) > 0
	}
	switch {
	case len(spaces) == 0:
	case !svc && !eps:
		add(5, opsAsk{What: "Services and their endpoints", Why: "This collector does not write them.", Cost: "Whether traffic reaches the pods, and which of them get it",
			Cmd: perNS("kubectl get svc,endpointslices -n %s -o yaml")})
	case !eps:
		add(5, opsAsk{What: "The endpoints of the Services", Why: "This collector does not write them.", Cost: "Which pods the traffic goes to", Cmd: perNS("kubectl get endpointslices -n %s -o yaml")})
	case !svc:
		add(5, opsAsk{What: "The Services", Why: "This collector does not write them.", Cost: "Under which name and port clients connect", Cmd: perNS("kubectl get svc -n %s -o yaml")})
	}

	opsAccMissingSecrets(c, pick, func(a opsAsk) { add(6, a) })
	opsAccMissingEvents(c, pick, spaces, func(rank int, a opsAsk) { add(rank, a) })

	// Who changed what, and when it was made.
	managed := false
	for _, o := range c.Objs {
		if managed = len(whyManagedFields(o.k3dRawItem)) > 0; managed {
			break
		}
	}
	dated := len(c.Objs) == 0
	if x != nil {
		for i := range x.Objects {
			managed, dated = managed || len(x.Objects[i].Managers) > 0, dated || x.Objects[i].Created != ""
		}
	}
	if cmd := opsAccManagersCmd(c, pick); !managed && cmd != "" {
		add(8, opsAsk{What: "Who changed an object", Why: "Field managers are not written into the capture.", Cost: "The person or program behind a change, and when they made it", Cmd: cmd})
	}
	for _, o := range c.Objs {
		if dated = dated || o.Metadata.CreationTimestamp != ""; dated {
			break
		}
	}
	if !dated && len(spaces) > 0 {
		add(9, opsAsk{What: "When each object was created", Why: "This collector leaves creation times out.", Cost: "The age of a ConfigMap, a claim or a revision, and so their place on the timeline",
			Cmd: perNS("kubectl get all,cm,secret,pvc -n %s -o custom-columns=KIND:.kind,NAME:.metadata.name,CREATED:.metadata.creationTimestamp")})
	}

	sort.SliceStable(rows, func(i, j int) bool { return rows[i].rank < rows[j].rank })
	out := []opsAsk{}
	for _, r := range rows {
		out = append(out, r.opsAsk)
	}
	return out
}

// opsAccHasPrevious: the log a container left when it ended is in the capture. why is what the cluster
// answered when DBCanvas asked for it and got none.
func opsAccHasPrevious(c *opsCase, ns, pod, ct string) (ok bool, why string) {
	if l := c.accExtra().Log(ns, pod, ct); l != nil {
		if l.File != "" && len(c.Files[l.File]) > 0 {
			return true, ""
		}
		why = l.Error
	}
	for _, f := range []string{ns + "/" + pod + "/" + ct + ".previous.log", opsExtraDir + "previous/" + ns + "/" + pod + "/" + ct + ".log", opsExtraDir + ns + "/" + pod + "/" + ct + ".previous.log"} {
		if len(c.Files[f]) > 0 {
			return true, ""
		}
	}
	return false, why
}

// opsAccMissingLogs: the logs of containers that ended, of pods that were starting, of pods the collector
// has nothing of, and the server's own log where the pod's output is not it.
func opsAccMissingLogs(c *opsCase, pick string, add func(int, opsAsk)) {
	type ended struct {
		o                      *opsObj
		ct, reason, code, said string
		at                     int64
	}
	var dead []ended
	var coming, silent, server []*opsObj
	why := map[string]string{}
	for _, e := range c.accErrors() {
		if e.Kind == "log" {
			why[e.NS+"/"+e.Pod] = e.Reason
		}
	}
	for _, o := range c.Kind("Pod") {
		ns, name := o.Metadata.Namespace, o.Metadata.Name
		if isSystemNamespace(ns) || !opsIn(c.ClusterOf(o.Ref()), pick) {
			continue
		}
		ran := false
		for _, cs := range opsAccContainers(o) {
			ran = ran || opsAccRan(cs)
			t, _ := opsAt(cs, "lastState.terminated").(map[string]any)
			n := opsText1(cs["restartCount"])
			if t == nil && (n == "" || n == "0") {
				continue
			}
			code, reason := opsText1(t["exitCode"]), opsText1(t["reason"])
			ct := opsText1(cs["name"])
			if have, said := opsAccHasPrevious(c, ns, name, ct); !have && (code != "0" || reason == "OOMKilled") {
				dead = append(dead, ended{o, ct, reason, code, said, opsMS(opsText1(t["finishedAt"]))})
			}
		}
		up := opsAccComingUp(o)
		switch {
		case up:
			coming = append(coming, o)
		case ran && !opsAccHasLog(c, ns, name):
			silent = append(silent, o)
		}
		if ct := opsAccDBContainer(o); (ct == "mongod" || ct == "database") && !up && opsAccDBRan(o) && !opsAccHasServerLog(c, o, ct) {
			server = append(server, o)
		}
	}

	if len(dead) > 0 {
		// The last one to end is the one to ask about first.
		sort.SliceStable(dead, func(i, j int) bool { return dead[i].at > dead[j].at })
		var cmds, pods []string
		for i, d := range dead {
			if i < 5 {
				cmds = append(cmds, "kubectl logs "+opsAccSh(d.o.Metadata.Name)+" -n "+opsAccSh(d.o.Metadata.Namespace)+" -c "+opsAccSh(d.ct)+" --previous")
			}
			if !slices.Contains(pods, d.o.Metadata.Name) {
				pods = append(pods, d.o.Metadata.Name)
			}
		}
		d := dead[0]
		a := opsAsk{What: "The log of the container that ended: " + d.ct + " of " + d.o.Metadata.Name, Why: "The collector keeps the log of the current container only.", Cmd: strings.Join(cmds, "\n")}
		if d.said != "" {
			a.Why = "DBCanvas asked for it and the cluster did not have it any more: " + strings.TrimRight(whyCut(k8sMaskText(d.said), 160), ".") + "."
			a.Get = "Where the cluster's logs are shipped somewhere, look there"
		}
		known := d.reason
		if d.code != "" {
			known = strings.TrimPrefix(known+", exit code "+d.code, ", ")
		}
		if d.at > 0 {
			known += ", at " + opsAccWhen(c, d.at)
		}
		a.Cost = "What it wrote before its last exit"
		if known != "" {
			a.Cost += "; the capture knows only this: " + known
		}
		if d.reason == "OOMKilled" {
			a.What = "The log of the container that was killed for memory: " + d.ct + " of " + d.o.Metadata.Name
			a.Cost = "What it was doing when it was killed" + map[bool]string{true: " at " + opsAccWhen(c, d.at)}[d.at > 0]
		}
		if len(dead) > 1 {
			a.What = fmt.Sprintf("The logs of %s containers that ended, in %s", opsCount(len(dead)), opsAccSomeOf(pods, 3))
			a.Cost = "What each wrote before its last exit"
		}
		add(1, a)
	}
	names := func(l []*opsObj) (out []string) {
		for _, o := range l {
			out = append(out, o.Metadata.Name)
		}
		return out
	}
	logs := func(l []*opsObj) string {
		var cmds []string
		for i, o := range l {
			if i < 5 {
				cmds = append(cmds, opsAccLogsCmd(o.Metadata.Namespace, o.Metadata.Name))
			}
		}
		return strings.Join(cmds, "\n")
	}
	if n := len(coming); n > 0 {
		a := opsAsk{What: "The logs of " + opsAccSomeOf(names(coming), 3), Why: "This was captured while " + plural(n, "it was", "they were") + " still starting; the collector gets no log from a pod with a container that has not started.",
			Cost: "The error itself, if " + plural(n, "it does", "they do") + " not come up", Get: "Capture again once " + plural(n, "it is", "they are") + " up, or after ten minutes if " + plural(n, "it is", "they are") + " not",
			Cmd: opsAccCollectAgain(c, pick)}
		add(1, a)
	}
	if n := len(silent); n > 0 {
		reason := "The collector has nothing of " + plural(n, "it", "them") + " and does not say why."
		for _, o := range silent {
			if w := why[o.Metadata.Namespace+"/"+o.Metadata.Name]; w != "" {
				reason = "The collector could not read " + plural(n, "it", "them") + ": " + w + "."
			}
		}
		add(2, opsAsk{What: "The logs of " + opsAccSomeOf(names(silent), 3), Why: reason, Cost: "Everything " + plural(n, "this pod", "these pods") + " wrote", Cmd: logs(silent)})
	}
	if n := len(server); n > 0 {
		engine, cmds := map[string]string{"mongod": "mongod", "database": "PostgreSQL"}[opsAccDBContainer(server[0])], []string{}
		for i, o := range server {
			if i == 3 {
				break
			}
			at := "kubectl exec " + opsAccSh(o.Metadata.Name) + " -n " + opsAccSh(o.Metadata.Namespace) + " -c " + opsAccDBContainer(o) + " -- "
			if opsAccDBContainer(o) == "mongod" {
				cmds = append(cmds, at+"sh -c 'tail -n 5000 /data/db/logs/mongod*.log'")
			} else {
				cmds = append(cmds, at+"sh -c 'tail -n 5000 /pgdata/pg*/log/*.log'")
			}
		}
		add(2, opsAsk{What: "The " + engine + " server log of " + opsAccSomeOf(names(server), 3), Why: "The server writes it to a file in the pod, and this collector takes the pod's output only.",
			Cost: "Elections, failed connections, slow or refused work: what the database saw", Cmd: strings.Join(cmds, "\n")})
	}
}

// opsAccHasServerLog: the database's own log is among a pod's files. The newer collector writes one log
// per container and, for PostgreSQL, the server's files.
func opsAccHasServerLog(c *opsCase, o *opsObj, ct string) bool {
	pre := o.Metadata.Namespace + "/" + o.Metadata.Name + "/"
	for f, d := range c.Files {
		rest, ok := strings.CutPrefix(f, pre)
		if !ok || len(d) == 0 {
			continue
		}
		if ct == "mongod" && (rest == "logs.log" || rest == "mongod.log" || strings.HasSuffix(rest, "/mongod.log")) ||
			ct == "database" && (rest == "logs.log" || strings.HasPrefix(rest, "pg_log/")) {
			return true
		}
	}
	return false
}

// opsAccMadeSecret are the names operators give to what they make, or read only where somebody made it.
var opsAccMadeSecret = regexp.MustCompile(`^internal-|-certs?$|-env-vars-|-log-collector$|-mysql-init$|-encryption-keys?$|-vault$|-pgbackrest$`)

// opsAccMissingSecrets: a Secret that is named may lack the key that is read from it. The capture has the
// names, for certificates their text, and no other content.
func opsAccMissingSecrets(c *opsCase, pick string, add func(opsAsk)) {
	names, absent := map[string][]string{}, []string{}
	put := func(ns, name string) {
		if ns == "" || name == "" || slices.Contains(names[ns], name) {
			return
		}
		if o := c.Obj("Secret", ns, name); o != nil && o.Get("data") != nil {
			return // its keys are in the capture
		}
		if x := c.accExtra(); x.Secret(ns, name) != nil || x.Read(opsStepSecrets, ns) {
			return // so are they here, or it is known not to exist
		}
		if len(c.Files[ns+"/"+name]) > 0 {
			return // its certificates are
		}
		names[ns] = append(names[ns], name)
	}
	// The ones that seem to be absent, then those the resource names: what an operator makes for itself
	// (certificates, its internal users) is not worth a question.
	if v := c.Security(); v != nil {
		for _, r := range v.Secrets {
			if r.State == "absent" && opsIn(r.Cluster, pick) && !isSystemNamespace(r.NS) {
				absent = append(absent, r.Name)
				put(r.NS, r.Name)
			}
		}
	}
	for _, cr := range c.M.CRs {
		if opsIn(c.ClusterOf(&opsRef{Kind: cr.Kind, NS: cr.Namespace, Name: cr.Name}), pick) {
			for _, s := range cr.SecretRefs {
				if !opsAccMadeSecret.MatchString(s) {
					put(cr.Namespace, s)
				}
			}
		}
	}
	if len(names) == 0 {
		return
	}
	var cmds, all []string
	for _, ns := range whySortedKeys(names) {
		l := names[ns]
		all = append(all, l...)
		if len(l) > 6 {
			l = l[:6]
		}
		var q []string
		for _, n := range l {
			q = append(q, opsAccSh(n))
		}
		if len(q) == 1 {
			cmds = append(cmds, "kubectl get secret "+q[0]+" -n "+opsAccSh(ns)+" -o jsonpath='{.data}' | jq -c keys")
			continue
		}
		cmds = append(cmds, "for s in "+strings.Join(q, " ")+`; do echo "$s: $(kubectl get secret "$s" -n `+opsAccSh(ns)+` -o jsonpath='{.data}' | jq -c keys)"; done`)
	}
	a := opsAsk{What: "Which keys are in " + plural(len(all), "the Secret ", "the Secrets ") + opsAccSomeOf(all, 3), Why: "Left out on purpose: a capture holds no Secret's content.",
		Cost: "Whether a key that a pod or a backup reads is there", Cmd: strings.Join(cmds, "\n")}
	a.Get = "The command prints the names of the keys, never their values"
	if len(absent) > 0 {
		a.Cost += "; " + opsAccSomeOf(absent, 2) + plural(len(absent), " seems", " seem") + " not to exist at all"
	}
	add(a)
}

// opsAccMissingEvents: Kubernetes keeps an event for an hour. It is told only when the cluster is older.
func opsAccMissingEvents(c *opsCase, pick string, spaces []string, add func(int, opsAsk)) {
	oldest := int64(0)
	for _, e := range c.Moment.Events {
		if !slices.Contains(spaces, e.Namespace) {
			continue
		}
		if t := opsMS(firstNonEmpty(e.First, e.Last)); t > 0 && (oldest == 0 || t < oldest) {
			oldest = t
		}
	}
	began := int64(0)
	for _, s := range opsAccServes(c, pick) {
		if s.Began > 0 && (began == 0 || s.Began < began) {
			began = s.Began
		}
	}
	at := c.At.UnixMilli()
	switch {
	case len(spaces) == 0:
	case oldest == 0:
		var l []string
		for _, ns := range spaces {
			l = append(l, "kubectl get events -n "+opsAccSh(ns)+" -o yaml")
		}
		add(3, opsAsk{What: "Kubernetes' events", Why: "There are none in the capture. The API server keeps them for about an hour, so a quiet cluster has none.",
			Cost: "Why a pod was not scheduled, pulled, mounted or kept alive", Cmd: strings.Join(l, "\n")})
	case began > 0 && oldest-began > 10*time.Minute.Milliseconds() && at-oldest < 6*time.Hour.Milliseconds():
		add(7, opsAsk{What: "Events from before " + opsAccWhen(c, oldest), Why: "The API server drops them after about an hour.", Cost: "What led up to it: before that time only the logs and the objects' own dates speak",
			Get: "An earlier capture, if one was taken, or the cluster's monitoring"})
	}
}

// opsAccManagersCmd asks for the field managers of what people change: the resource and its ConfigMaps.
func opsAccManagersCmd(c *opsCase, pick string) string {
	var l []string
	for _, cl := range c.Clusters() {
		o := c.ByRef(cl.Obj)
		if o == nil || !opsIn(cl.ID, pick) || len(l) >= 3 {
			continue
		}
		args := []string{opsAccKindArg(o) + "/" + o.Metadata.Name}
		for _, cm := range c.Kind("ConfigMap") {
			// The rendered configuration, as far as it is this cluster's: cluster1-pxc.
			if cm.Metadata.Namespace == cl.NS && len(args) < 4 && strings.HasPrefix(cm.Metadata.Name, cl.Obj.Name+"-") && c.ClusterOf(cm.Ref()) == cl.ID {
				args = append(args, "configmap/"+cm.Metadata.Name)
			}
		}
		for i := range args {
			args[i] = opsAccSh(args[i])
		}
		l = append(l, "kubectl get "+strings.Join(args, " ")+" -n "+opsAccSh(cl.NS)+" -o yaml --show-managed-fields")
	}
	return strings.Join(l, "\n")
}

// ---------------------------------------------------------------- coverage

// opsAccWasRead says whether anything on this page was read from a file.
func opsAccWasRead(c *opsCase, file string) bool {
	logs := opsMemo(c, "readlogs", func() map[string]bool {
		out := map[string]bool{}
		for _, in := range c.M.logInputs {
			out[c.LogFile(in.Name)] = true
		}
		return out
	})
	p := strings.Split(file, "/")
	base := p[len(p)-1]
	switch {
	case logs[file]:
		return true
	case strings.HasPrefix(file, opsExtraDir), strings.HasSuffix(base, ".yaml"), base == "errors.txt" && len(p) == 1, base == "summary.txt":
		return true
	case len(p) == 2: // a certificate's text, named after its Secret
		return bytes.Contains(c.Files[file], []byte("Certificate:"))
	case base == "grastate.dat", base == "gvwstate.dat", base == "patronictl-list.log", base == "pgbackrest-info.log":
		return true
	case len(p) > 3 && strings.HasSuffix(base, ".log"): // files copied off a database's disk
		return base != "mysqld.post.processing.log"
	}
	return false
}

func opsCoverageOf(c *opsCase) opsCoverage {
	return opsMemo(c, "coverage", func() opsCoverage {
		v := opsCoverage{Notes: []string{}, Errors: []opsAsk{}}
		v.Files, v.Bytes = opsArchiveSize(c)
		for f := range c.Files {
			if opsAccWasRead(c, f) {
				v.Read++
			}
		}
		newer := false
		for f := range c.Files {
			newer = newer || strings.HasPrefix(f, "cluster-scope/")
		}
		v.Collector = "pt-k8s-debug-collector up to 3.6: one log per pod"
		if newer {
			v.Collector = "pt-k8s-debug-collector 3.7 or newer: one log per container"
		}
		if x := c.accExtra(); x != nil {
			if x.Info.Collector != "" {
				v.Collector = "pt-k8s-debug-collector " + x.Info.Collector
			}
			if len(x.Info.Steps) > 0 {
				v.Collector += ", with what DBCanvas read beside it"
			}
			if l := x.Info.Options.Namespaces; len(l) > 0 {
				v.Notes = append(v.Notes, "Only "+plural(len(l), "the namespace ", "the namespaces ")+opsAccAnd(l)+plural(len(l), " was", " were")+" captured.")
			}
			if n := x.Info.Options.LogLines; n > 0 {
				v.Notes = append(v.Notes, fmt.Sprintf("Only the last %d lines of each log were kept.", n))
			}
			if x.Info.Options.NoSummaries {
				v.Notes = append(v.Notes, "Taken without the database summaries.")
			}
			for _, l := range append(slices.Clone(x.Info.Cut), x.Info.Warnings...) {
				v.Notes = append(v.Notes, opsAccSentence(k8sMaskText(l)))
			}
		}
		line := []string{fmt.Sprintf("%d %s read", v.Read, plural(v.Read, "file", "files"))}
		say := func(n int, one, many string) {
			if n > 0 {
				line = append(line, fmt.Sprintf("%d %s", n, plural(n, one, many)))
			}
		}
		without, coming, pods := 0, 0, 0
		for _, o := range c.Kind("Pod") {
			if isSystemNamespace(o.Metadata.Namespace) {
				continue
			}
			pods++
			if opsAccComingUp(o) {
				coming++
			}
			if !opsAccHasLog(c, o.Metadata.Namespace, o.Metadata.Name) {
				without++
			}
		}
		if coming > 0 {
			line = append(line, "taken while "+fmt.Sprint(coming)+plural(coming, " pod was starting", " pods were starting"))
			v.Notes = append(v.Notes, "Taken while "+opsCount(coming)+plural(coming, " pod was", " pods were")+" still starting: such a pod gives no log, and a database that has not started has written none. A capture taken once the cluster has settled says more.")
		}
		say(without, "pod without logs", "pods without logs")
		if len(c.Kind("Node")) == 0 {
			line = append(line, "no nodes")
		}
		if pods == 0 {
			line = append(line, "no pods")
		}
		if len(c.Moment.Events) == 0 {
			line = append(line, "no events")
		}
		v.Errors = append(v.Errors, opsAccErrorCosts(c)...)
		cost := 0
		for _, e := range v.Errors {
			if !strings.HasPrefix(e.Cost, "nothing") && !strings.HasPrefix(e.Cost, "little") {
				cost++
			}
		}
		say(cost, "thing the collector could not read", "things the collector could not read")
		if v.Sampled = opsSampledOf(c); len(v.Sampled) > 0 {
			say(len(v.Sampled), "large log read at both ends", "large logs read at both ends")
			v.Notes = append(v.Notes, "Of "+opsAccSomeOf(v.Sampled, 3)+" only the beginning and the end were read: the middle is on disk and opens in Files.")
		}
		if n := v.Files - v.Read; n > 0 {
			v.Notes = append(v.Notes, fmt.Sprintf("%d %s in the archive and not used by any reading: the system namespaces' logs and texts that repeat an object. Files opens them.", n, plural(n, "file is", "files are")))
		}
		v.Line = strings.Join(line, " · ")
		return v
	})
}

// ---------------------------------------------------------------- the request for whoever runs the cluster

// opsAsksFor is everything worth asking for: what the problems need first, then what the capture lacks,
// then what the collector failed at. The same command is asked for once.
func opsAsksFor(c *opsCase, probs []*opsProblem, pick string) []opsAsk {
	out, seen := []opsAsk{}, map[string]bool{}
	add := func(l []opsAsk) {
		for _, a := range l {
			cmds := []string{}
			for _, x := range strings.Split(a.Cmd, "\n") {
				if x = strings.TrimSpace(x); x != "" && !seen[x] {
					seen[x] = true
					cmds = append(cmds, x)
				}
			}
			if a.Cmd != "" && len(cmds) == 0 || a.Cmd == "" && (a.Get == "" || seen[a.What]) {
				continue // asked for already, or nothing anybody can do
			}
			seen[a.What] = true
			a.Cmd = strings.Join(cmds, "\n")
			out = append(out, a)
		}
	}
	for _, p := range probs {
		if p.Aside == nil {
			add(p.Ask)
		}
	}
	add(opsAccMissingFor(c, pick))
	for _, e := range opsAccErrorCosts(c) {
		// The logs and summaries it could not read are rows of the capture's own already.
		if strings.HasPrefix(e.Cmd, "kubectl get ") || strings.HasPrefix(e.Cmd, "kubectl exec ") && !strings.Contains(e.What, "summary") {
			add([]opsAsk{e})
		}
	}
	return out
}

func opsAccSentence(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return ""
	}
	return strings.TrimRight(opsAccUpper(s), ".") + "."
}

// opsAskText is one message to send as it is.
func opsAskText(c *opsCase, asks []opsAsk) string {
	var b strings.Builder
	day := c.At.UTC().Format("2 January 2006, 15:04 UTC")
	if len(asks) == 0 {
		return "Hello,\n\nThank you for the capture of " + day + ". It has all we need for now.\n"
	}
	fmt.Fprintf(&b, "Hello,\n\nThank you for the capture of %s. ", day)
	run := 0
	for _, a := range asks {
		if a.Cmd != "" {
			run++
		}
	}
	switch {
	case run == 0:
		b.WriteString("It leaves one thing open that you may be able to help with.\n")
	case run == 1:
		b.WriteString("To settle what it leaves open, please run this against the same cluster and send us the output.\n")
	default:
		fmt.Fprintf(&b, "To settle what it leaves open, please run the commands below against the same cluster and send us the output of each.\n")
	}
	if run > 0 {
		b.WriteString("They only read: nothing on the cluster is changed. Please look through the output before you send it and take out what should not leave your site.\n")
	}
	for i, a := range asks {
		fmt.Fprintf(&b, "\n%d. %s\n", i+1, opsAccSentence(a.What))
		if a.Cost != "" {
			b.WriteString("   What it tells us: " + opsAccLower(strings.TrimRight(a.Cost, ".")) + "." + "\n")
		}
		if a.Why != "" {
			b.WriteString("   Why it is not in the capture: " + opsAccLower(strings.TrimRight(a.Why, ".")) + "." + "\n")
		}
		if a.Get != "" {
			b.WriteString("   " + opsAccSentence(a.Get) + "\n")
		}
		if a.Cmd != "" {
			b.WriteString("\n")
			for _, l := range strings.Split(a.Cmd, "\n") {
				b.WriteString("       " + l + "\n")
			}
		}
	}
	b.WriteString("\nThank you.\n")
	return b.String()
}

func (a *App) handleOpsAsk(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	pick := c.opsPick(r)
	var asks []opsAsk
	if id := r.URL.Query().Get("problem"); id != "" {
		p := a.opsProblemByID(c, id)
		if p == nil {
			writeErr(w, http.StatusNotFound, "that problem is not in this capture")
			return
		}
		asks = opsSome(p.Ask)
	} else {
		probs := a.opsProblemsFor(c, pick)
		opsRank(probs)
		asks = opsAsksFor(c, probs, pick)
	}
	writeJSON(w, http.StatusOK, map[string]any{"asks": asks, "text": opsAskText(c, asks)})
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/ask", Group: gOpSum, Handler: m((*App).handleOpsAsk),
		Summary: "What to ask whoever runs the cluster for, as a list and as one message with the commands filled in: ?src=, ?cluster=, or ?problem= for what one problem needs."})
}
