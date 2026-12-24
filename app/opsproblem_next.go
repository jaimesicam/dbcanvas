package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// opsproblem_next.go: what to do about a problem, in the words and with the paths of the operator that
// runs the cluster. Every command is filled in with the capture's own names. None is ever run.

// opsCRShort is what kubectl calls a custom resource. The Percona operators' own short names; the full
// name for the others, since "cluster" can be anybody's.
var opsCRShort = map[string]string{"perconaxtradbcluster": "pxc", "perconaxtradbclusterbackup": "pxc-backup", "perconaxtradbclusterrestore": "pxc-restore",
	"perconaservermongodb": "psmdb", "perconaservermongodbbackup": "psmdb-backup", "perconaservermongodbrestore": "psmdb-restore",
	"perconaservermysql": "ps", "perconaservermysqlbackup": "ps-backup", "perconaservermysqlrestore": "ps-restore",
	"perconapgcluster": "pg", "perconapgbackup": "pg-backup", "perconapgrestore": "pg-restore"}

func opsResource(o *opsObj) string {
	k := strings.ToLower(o.Kind)
	if s := opsCRShort[k]; s != "" {
		return s
	}
	if g := k8sGroupOf(o.k3dRawItem); g != "" && !k8sBuiltinGroup(g) {
		return k + "s." + g
	}
	return k
}

// opsKubectl is "kubectl -n <ns> ".
func opsKubectl(ns string) string {
	if ns == "" {
		return "kubectl "
	}
	return "kubectl -n " + ns + " "
}

func opsShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// opsOpDoc is the operator's documentation for its custom resource, and for a cluster that is down.
func opsOpDoc(cr *opsObj, what string) string {
	if cr == nil {
		return ""
	}
	switch strings.ToLower(cr.Kind) {
	case "perconaxtradbcluster":
		return "https://docs.percona.com/percona-operator-for-mysql/pxc/" + orDefault(what, "operator") + ".html"
	case "perconaservermysql":
		return "https://docs.percona.com/percona-operator-for-mysql/ps/operator.html"
	case "perconaservermongodb":
		return "https://docs.percona.com/percona-operator-for-mongodb/operator.html"
	case "perconapgcluster":
		return "https://docs.percona.com/percona-operator-for-postgresql/"
	case "postgrescluster":
		return "https://access.crunchydata.com/documentation/postgres-operator/latest"
	case "cluster":
		return "https://cloudnative-pg.io/documentation/current/"
	case "databasecluster":
		return "https://docs.percona.com/everest/"
	}
	return ""
}

// partOf is where a pod's settings are in the custom resource on top: "spec.pxc", "spec.replsets[0]",
// "spec.instances[1]". "" when the resource has no place for them.
func (b *opsBuild) partOf(cr *opsObj, p *whyPod) string {
	if cr == nil {
		return ""
	}
	db, ok := k8sDBPodOf(p.it)
	comp := p.it.Metadata.Labels[compLabel]
	switch strings.ToLower(cr.Kind) {
	case "perconaxtradbcluster":
		if db.kind == "pxc" || db.proxy == "haproxy" || db.proxy == "proxysql" {
			return "spec." + orDefault(db.proxy, "pxc")
		}
	case "perconaservermysql":
		switch {
		case db.kind == "mysql":
			return "spec.mysql"
		case db.proxy != "":
			return "spec.proxy." + db.proxy
		case comp == "orchestrator":
			return "spec.orchestrator"
		}
	case "perconaservermongodb":
		switch db.kind {
		case "config":
			return "spec.sharding.configsvrReplSet"
		case "mongos":
			return "spec.sharding.mongos"
		case "mongo":
			for i, rs := range opsList(cr.Get("spec.replsets")) {
				if opsText1(rs["name"]) == db.set {
					at := fmt.Sprintf("spec.replsets[%d]", i)
					if sub := map[string]string{"nonVoting": ".nonvoting", "hidden": ".hidden", "arbiter": ".arbiter"}[comp]; sub != "" {
						at += sub
					}
					return at
				}
			}
		}
	case "perconapgcluster", "postgrescluster":
		if db.proxy != "" {
			return "spec.proxy.pgBouncer"
		}
		for i, in := range opsList(cr.Get("spec.instances")) {
			if n := p.it.Metadata.Labels[pgoLabel+"instance-set"]; n != "" && orDefault(opsText1(in["name"]), "00") == n {
				return fmt.Sprintf("spec.instances[%d]", i)
			}
		}
	case "cluster":
		if db.kind == "pg" {
			return "spec"
		}
	case "databasecluster":
		if ok && (db.proxy != "" || db.kind == "mongos") {
			return "spec.proxy"
		}
		if ok {
			return "spec.engine"
		}
	}
	return ""
}

// opsLimitPath is where a resource limit of a part goes. OpenEverest has one number, not two.
func opsLimitPath(cr *opsObj, part, res string) string {
	if strings.EqualFold(cr.Kind, "DatabaseCluster") {
		return part + ".resources." + res
	}
	return part + ".resources.limits." + res
}

func opsRequestPath(cr *opsObj, part, res string) string {
	if strings.EqualFold(cr.Kind, "DatabaseCluster") {
		return part + ".resources." + res
	}
	return part + ".resources.requests." + res
}

// opsPatch is the command that sets one field of a resource. A merge patch replaces a list whole, so
// a path through a list is a JSON patch: it adds the deepest thing that is not there yet.
func opsPatch(cr *opsObj, p string, value any) string {
	head := opsKubectl(cr.Metadata.Namespace) + "patch " + opsResource(cr) + " " + cr.Metadata.Name
	steps := opsSteps(p)
	if !strings.Contains(p, "[") {
		var doc any = value
		for i := len(steps) - 1; i >= 0; i-- {
			doc = map[string]any{steps[i]: doc}
		}
		j, _ := json.Marshal(doc)
		return head + " --type merge -p " + opsShellQuote(string(j))
	}
	at, ptr, n := "", "", 0
	for i, s := range steps {
		next := at
		switch {
		case strings.HasPrefix(s, "["):
			next += s
		case at == "":
			next = s
		default:
			next += "." + s
		}
		if i > 0 && cr.Get(at) == nil {
			break
		}
		at, n = next, i+1
		ptr += "/" + strings.ReplaceAll(strings.ReplaceAll(strings.Trim(s, "[]"), "~", "~0"), "/", "~1")
	}
	doc := value
	for i := len(steps) - 1; i >= n; i-- {
		doc = map[string]any{steps[i]: doc}
	}
	op := "add" // on a field that exists, add replaces it
	j, _ := json.Marshal([]map[string]any{{"op": op, "path": ptr, "value": doc}})
	return head + " --type json -p " + opsShellQuote(string(j))
}

// opsUnset is the command that takes a field away.
func opsUnset(cr *opsObj, p string) string {
	ptr := ""
	for _, s := range opsSteps(p) {
		ptr += "/" + strings.Trim(s, "[]")
	}
	return opsKubectl(cr.Metadata.Namespace) + "patch " + opsResource(cr) + " " + cr.Metadata.Name + ` --type json -p '[{"op":"remove","path":"` + ptr + `"}]'`
}

// opsFindValue is every path under spec whose value is exactly this text, the shortest first.
func opsFindValue(o *opsObj, want string) (out []string) {
	opsWalk(o, func(p, _ string, v any) {
		if s, ok := v.(string); ok && s == want {
			out = append(out, p)
		}
	})
	return out
}

// opsFindKey is every path under spec whose last field has this name.
func opsFindKey(o *opsObj, key string) (out []string) {
	opsWalk(o, func(p, k string, v any) {
		if k == key {
			out = append(out, p)
		}
	})
	return out
}

func opsWalk(o *opsObj, f func(p, key string, v any)) {
	if o == nil {
		return
	}
	var walk func(p, key string, v any)
	walk = func(p, key string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for _, k := range whySortedKeys(x) {
				walk(p+"."+k, k, x[k])
			}
		case []any:
			for i, y := range x {
				walk(p+"["+strconv.Itoa(i)+"]", key, y)
			}
		default:
			f(p, key, v)
		}
	}
	walk("spec", "", o.Get("spec"))
}

// owner says who writes the workload, so that nobody changes the wrong thing.
func (b *opsBuild) owner(cr *opsObj, p *whyPod) string {
	me := b.workOf(p)
	switch {
	case cr == nil:
		return ""
	case me == nil:
		return "The operator makes the pods from the custom resource."
	case strings.EqualFold(cr.Kind, "DatabaseCluster"):
		return "OpenEverest writes the operator's resource and that writes " + me.Kind + " " + me.Metadata.Name + ". Change the DatabaseCluster: anything changed below it is put back."
	}
	return "The operator writes " + me.Kind + " " + me.Metadata.Name + " from the custom resource. Change the custom resource: a change made on the " + me.Kind + " is put back."
}

// setNext adds the command that sets a field for a pod's part: in the custom resource when there is
// one, on its workload when nobody owns that.
func (d *opsDraft) setNext(title, text string, cr *opsObj, p *whyPod, field string, value any, plain string) {
	if cr != nil && field != "" {
		d.Next = append(d.Next, opsNext{Title: title, Text: strings.TrimSpace(d.b.owner(cr, p) + " " + text), Cmd: opsPatch(cr, field, value), Doc: opsOpDoc(cr, "")})
		return
	}
	d.next(title, text, plain)
}

// opsBig writes a number of bytes as the quantity a person would type: 4Gi, 512Mi.
func opsQtyText(n int64) string {
	const mi, gi = 1 << 20, 1 << 30
	switch {
	case n%gi == 0:
		return fmt.Sprintf("%dGi", n/gi)
	case n >= 10*gi:
		return fmt.Sprintf("%dGi", (n+gi-1)/gi)
	}
	return fmt.Sprintf("%dMi", (n+mi-1)/mi)
}

// opsRoomFor is a memory limit that holds a database setting with a quarter to spare, rounded up to
// what people write: half a GiB below 4, whole ones above.
func opsRoomFor(setting int64) int64 {
	want := setting*4/3 + 1
	step := int64(1 << 29)
	if want > 4<<30 {
		step = 1 << 30
	}
	return (want + step - 1) / step * step
}

// tryAgain is how a pod is made again once the cause is gone. A StatefulSet's pod that hangs is not
// replaced by the controller while it is not ready: Kubernetes calls that a forced rollback.
func (d *opsDraft) tryAgain(p *whyPod, why string) {
	d.next("Then let "+p.name+" start again", why, opsKubectl(p.ns)+"delete pod "+p.name)
}

func opsDescribe(p *whyPod) string { return opsKubectl(p.ns) + "describe pod " + p.name }

// askPrevious asks for the log of the run that ended, when the capture does not have it.
func (d *opsDraft) askPrevious(p *whyPod, cont string, cost string) {
	if slices.ContainsFunc(d.b.logFiles(p, cont), func(t opsLogTail) bool { return t.Prev }) {
		return
	}
	cmd := opsKubectl(p.ns) + "logs " + p.name + " -c " + cont + " --previous"
	d.ask("the log of "+p.name+"'s run before the last restart", "the collector keeps the log of the current container only", cost, cmd)
	d.step(opsConsequence, opsMissing, "", "What container "+cont+" said just before it ended", "The capture has the log of the container as it was at the capture, not of the one before.", nil)
	d.Steps[len(d.Steps)-1].Obj = &opsRef{Kind: "Pod", NS: p.ns, Name: p.name, Container: cont, UID: d.b.obj(p).Ref().UID}
}

// opsBadLine is a log line that says what went wrong, whichever engine wrote it.
var opsBadLine = regexp.MustCompile(`(?i)\[ERROR\]|\bERROR:|\berror\b|\bFATAL\b|\bpanic\b|\bfailed\b|\bfailure\b|cannot |can't |could not|refused|denied|no such|not found|no space|"s":"[EF]"|"level":"(?:error|fatal)"|aborting|expired|invalid|unknown variable|unrecognized`)

// throughEverest turns a change of the operator's resource into one of OpenEverest's: it writes the
// resource from its DatabaseCluster, and puts back what was changed below.
func (d *opsDraft) throughEverest() {
	for i := range d.Next {
		n := &d.Next[i]
		if !strings.Contains(n.Cmd, " patch ") && !strings.Contains(n.Cmd, " edit ") {
			continue
		}
		var l []*opsObj
		for _, ref := range d.Objs {
			o := d.b.c.ByRef(&ref)
			l = append(l, o, d.b.top(o))
		}
		for _, o := range l {
			if o == nil || o.Kind == "DatabaseCluster" || !strings.Contains(n.Cmd, " "+opsResource(o)+" "+o.Metadata.Name) {
				continue
			}
			if t := d.b.above(o); t != nil {
				n.Text = strings.TrimSpace(n.Text + " Do it in DatabaseCluster " + t.Metadata.Name + ": OpenEverest writes " + o.Kind + " " + o.Metadata.Name + " from it, and undoes a change made there.")
				n.Cmd = opsKubectl(t.Metadata.Namespace) + "edit " + opsResource(t) + " " + t.Metadata.Name
				n.Doc = ""
			}
			break
		}
	}
}
