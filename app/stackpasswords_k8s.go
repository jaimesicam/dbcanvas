package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"
	"time"
)

// stackpasswords_k8s.go — the part of the Passwords list that a Kubernetes cluster answers
// (stackpasswords.go is the list, stackpasswords_nodes.go the ordinary nodes).
//
// The passwords are read from the operators' Secrets each time they are asked for and kept
// nowhere: an operator makes and changes them itself, so a copy would go stale without a sign of
// it. Two things are not in a Secret DBCanvas can turn back into a sign-in, OpenEverest's admin
// and Grafana's, and come from what the deployment recorded.
//
// What kubectl prints here holds passwords, on its error path too, so no error text of it is
// logged or answered: a failure is told in the sentences below and nothing else.

// stackPwClusterTimeout is how long one cluster has for everything asked of it.
const stackPwClusterTimeout = 10 * time.Second

// stackPwKubectl runs kubectl on a cluster's server node.
type stackPwKubectl func(ctx context.Context, args ...string) (stdout, stderr string, code int, err error)

// ---------------------------------------------------------------- the clusters of a stack

// stackPwFrame is a Kubernetes frame of the design and what its deployment recorded.
type stackPwFrame struct {
	Frame    designFrame
	Members  []designNode // the server or control plane first
	State    string       // the server's deployment, "" when there is none
	ServerID string       // its container, when it runs
	Cfg      k3dConfig    // K3D only
	Recorded k3dSecrets   // K3D only
}

// stackPwFrames are the stack's Kubernetes frames.
func (a *App) stackPwFrames(st Stack) []stackPwFrame {
	doc := buildDoc(st)
	var out []stackPwFrame
	for _, f := range doc.Frames {
		if f.Type != "k3d" && f.Type != "kubeadm" {
			continue
		}
		x := stackPwFrame{Frame: f}
		for _, n := range doc.Nodes {
			if n.FrameID == f.ID && n.Type == f.Type {
				x.Members = append(x.Members, n)
			}
		}
		// The order both provisioners take: the first by label is the server.
		slices.SortStableFunc(x.Members, func(p, q designNode) int { return cmp.Compare(p.Label, q.Label) })
		for i, n := range x.Members {
			dep, err := a.store.GetDeployment(st.ID, n.ID)
			if err != nil {
				continue
			}
			var cfg k3dConfig // a Kubeadm node's record has the same "role"
			json.Unmarshal(dep.Config, &cfg)
			server := cfg.Role == "server" || cfg.Role == "control-plane"
			if !server && (i > 0 || cfg.Role != "") {
				continue
			}
			x.State, x.ServerID = dep.State, ""
			if dep.State == DeployRunning && server {
				x.ServerID = dep.ContainerID
			}
			if f.Type == "k3d" {
				x.Cfg = cfg
				json.Unmarshal(dep.Secrets, &x.Recorded)
			}
			if server {
				x.Members = append([]designNode{n}, slices.Delete(slices.Clone(x.Members), i, i+1)...)
				break
			}
		}
		out = append(out, x)
	}
	return out
}

func (x stackPwFrame) operator() string {
	if x.ServerID != "" {
		return x.Cfg.Operator
	}
	return strings.TrimSpace(x.Frame.K3DOperator)
}

func (x stackPwFrame) name() string { return orDefault(x.Frame.Label, x.Frame.ID) }

// group is the frame's own group, whose id the list and the cluster's own answer share.
func (x stackPwFrame) group(state, note string) stackPwGroup {
	kind := "Kubernetes (K3D)"
	if x.Frame.Type == "kubeadm" {
		kind = "Kubernetes (Kubeadm)"
	} else if d, ok := opdDoCRs[x.operator()]; ok {
		kind = d.Label
	}
	g := stackPwGroup{ID: "k8s:" + x.Frame.ID, Name: x.name(), Type: x.Frame.Type, FrameID: x.Frame.ID,
		Kind:  fmt.Sprintf("%s · %d %s", kind, len(x.Members), plural(len(x.Members), "node", "nodes")),
		State: state, Note: note, NodeIDs: []string{}, Nodes: []string{}, Accounts: []stackPwAccount{}}
	for _, n := range x.Members {
		g.NodeIDs = append(g.NodeIDs, n.ID)
		g.Nodes = append(g.Nodes, orDefault(n.Label, n.ID))
	}
	return g
}

// notRunning says why the cluster cannot be asked, or "" when it can.
func (x stackPwFrame) notRunning() string {
	switch {
	case x.State == "":
		return "Its passwords appear after it is deployed."
	case x.State == DeployStopped:
		return "The cluster is stopped. Start it to read its passwords."
	case x.State == DeployError:
		return "The cluster's last deployment failed, so its passwords cannot be read."
	case x.State != DeployRunning:
		return "The cluster is still being deployed. Its passwords appear when it is ready."
	case x.ServerID == "":
		return "The cluster's server node is not running."
	}
	return ""
}

// noDatabase is the note of a running cluster on which DBCanvas put no database, or "". What
// somebody installed there by hand has no name DBCanvas could look for.
func (x stackPwFrame) noDatabase() string {
	switch {
	case x.Frame.Type == "kubeadm":
		return "Databases installed here by hand are not listed. Their passwords are in the cluster's Secrets: open the control plane's console and run kubectl get secrets -A."
	case x.operator() == "":
		return "This cluster was deployed without an operator. Databases installed by hand are not listed; their Secrets are on the cluster's page, under Secrets & configs."
	}
	return ""
}

// stackPasswordClusters names the stack's Kubernetes clusters, without asking them anything.
func (a *App) stackPasswordClusters(st Stack) []stackPwGroup {
	out := []stackPwGroup{}
	for _, x := range a.stackPwFrames(st) {
		state, note := stackPwCluster, ""
		if x.State == DeployStopped || x.State == DeployError {
			// Asked for all the same: the answer says why, with what the deployment recorded, and can
			// be asked for again once it runs.
		} else if why := x.notRunning(); why != "" {
			state, note = stackPwUndeployed, why
		} else if why := x.noDatabase(); why != "" {
			state, note = stackPwReady, why
		}
		out = append(out, x.group(state, note))
	}
	return out
}

// stackClusterPasswords is what one Kubernetes cluster holds, read from it now; false when the
// stack has no such cluster.
func (a *App) stackClusterPasswords(ctx context.Context, st Stack, frameID string) ([]stackPwGroup, bool) {
	for _, x := range a.stackPwFrames(st) {
		if x.Frame.ID != frameID {
			continue
		}
		if why := x.notRunning(); why != "" {
			state := stackPwError
			if x.State == "" {
				state = stackPwUndeployed
			}
			g := x.group(state, why)
			g.Accounts = x.recorded()
			return []stackPwGroup{g}, true
		}
		if why := x.noDatabase(); why != "" {
			return []stackPwGroup{x.group(stackPwReady, why)}, true
		}
		ctx, cancel := context.WithTimeout(ctx, stackPwClusterTimeout)
		defer cancel()
		ctx = withEngine(ctx, a.docker) // k3d clusters are always Docker, even in a hybrid stack
		return x.read(ctx, func(ctx context.Context, args ...string) (string, string, int, error) {
			return a.kubectlOut(ctx, x.ServerID, args...)
		}), true
	}
	return nil, false
}

// recorded are the sign-ins known from the deployment alone. Both can be changed in their own
// pages, which DBCanvas is not told about.
func (x stackPwFrame) recorded() []stackPwAccount {
	out := []stackPwAccount{}
	if pw := x.Recorded.EverestPassword; pw != "" {
		acc := stackPwAccount{User: orDefault(x.Cfg.EverestUser, everestAdminUser), Password: pw, Use: "OpenEverest's administrator", Initial: true}
		if x.Cfg.EverestHostPort > 0 {
			acc.Link = fmt.Sprintf("http://localhost:%d/", x.Cfg.EverestHostPort)
		} else if strings.HasPrefix(x.Cfg.EverestURL, "http") {
			acc.Link = x.Cfg.EverestURL
		}
		out = append(out, acc)
	}
	if pw := x.Recorded.GrafanaPassword; pw != "" {
		acc := stackPwAccount{User: orDefault(x.Cfg.GrafanaUser, "admin"), Password: pw, Use: "Grafana's administrator", Initial: true}
		if strings.HasPrefix(x.Cfg.GrafanaURL, "http") { // "pending" until it has an address
			acc.Link = x.Cfg.GrafanaURL
		}
		out = append(out, acc)
	}
	return out
}

// ---------------------------------------------------------------- reading

// read asks the cluster for its databases' accounts.
func (x stackPwFrame) read(ctx context.Context, run stackPwKubectl) []stackPwGroup {
	container := k3dNodeContainer(x.Cfg.Cluster, 0)
	if x.Cfg.Operator == "everest" {
		return x.readEverest(ctx, run, container)
	}
	g := x.group(stackPwReady, "")
	def, known := opdDoCRs[x.Cfg.Operator]
	if !known {
		g.State, g.Note = stackPwError, "DBCanvas does not know where this cluster's operator keeps its passwords."
		return []stackPwGroup{g}
	}
	ns := orDefault(x.Cfg.Namespace, "default")
	objs, why := stackPwGet(ctx, run, "-n", ns, "get", "secrets,pods,"+def.Plural+"."+def.Group)
	if why != "" {
		g.State, g.Note, g.Accounts = stackPwError, why, x.recorded()
		return []stackPwGroup{g}
	}
	db := stackPwDatabase{Op: x.Cfg.Operator, Engine: x.Cfg.Operator, NS: ns, Name: x.Cfg.ClusterName, Container: container,
		CR: objs.cr(ns, x.Cfg.ClusterName), ProxySQL: x.Cfg.Proxy == "proxysql", AppSecret: x.Cfg.CNPGAppSecret}
	g.Accounts, g.Note = db.accounts(objs)
	if len(g.Accounts) == 0 {
		g.State = stackPwError
	}
	g.Accounts = append(g.Accounts, x.recorded()...)
	return []stackPwGroup{g}
}

// readEverest is the platform's own sign-in, then one group for each database it made.
func (x stackPwFrame) readEverest(ctx context.Context, run stackPwKubectl, container string) []stackPwGroup {
	own := x.group(stackPwReady, "")
	own.Accounts = x.recorded()
	def := opdDoCRs["everest"]
	// Every namespace: OpenEverest can be given more than the one the frame named.
	list, why := stackPwGet(ctx, run, "get", def.Res, "-A")
	if why != "" {
		own.State, own.Note = stackPwError, why
		return []stackPwGroup{own}
	}
	if len(list.CRs) == 0 {
		own.Note = "OpenEverest has no database yet. Each one it creates is listed here with its accounts."
	}
	out := []stackPwGroup{own}
	type answer struct {
		objs stackPwObjects
		why  string
	}
	read := map[string]answer{}
	for _, cr := range list.CRs {
		ns, name := opdDoStr(cr, "metadata", "namespace"), opdDoStr(cr, "metadata", "name")
		got, ok := read[ns]
		if !ok {
			got.objs, got.why = stackPwGet(ctx, run, "-n", ns, "get", "secrets,pods")
			read[ns] = got
		}
		db := stackPwDatabase{Op: "everest", Engine: opdDoStr(cr, "spec", "engine", "type"), NS: ns, Name: name, CR: cr, Container: container}
		kind := db.Engine
		if db.Engine == "postgresql" {
			db.Engine = "pg"
		}
		if d, ok := opdDoCRs[db.Engine]; ok {
			kind = d.Label
		}
		db.ProxySQL = opdDoStr(cr, "spec", "proxy", "type") == "proxysql"
		g := x.group(stackPwReady, "")
		g.ID, g.Name, g.Kind = own.ID+":"+ns+"/"+name, name, kind+" · made by OpenEverest"
		if got.why != "" {
			g.State, g.Note = stackPwError, got.why
		} else if g.Accounts, g.Note = db.accounts(got.objs); len(g.Accounts) == 0 {
			g.State = stackPwError
		}
		out = append(out, g)
	}
	return out
}

// stackPwGet runs one kubectl get and reads its answer; why is a sentence for the reader when it
// could not. That sentence never quotes kubectl (see the top of this file).
func stackPwGet(ctx context.Context, run stackPwKubectl, args ...string) (objs stackPwObjects, why string) {
	args = append(slices.Clone(args), "-o", "json", fmt.Sprintf("--request-timeout=%ds", int(stackPwClusterTimeout.Seconds())))
	out, stderr, code, err := run(ctx, args...)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return objs, fmt.Sprintf("The cluster did not answer within %d seconds.", int(stackPwClusterTimeout.Seconds()))
	case err != nil:
		return objs, "The cluster's server node could not be reached. It may be stopped."
	case code != 0 && strings.Contains(stderr, "have a resource type"):
		return objs, "The operator's resources are not in this cluster, so its databases are not known."
	case code != 0 && (strings.Contains(stderr, "refused") || strings.Contains(stderr, "Unable to connect") || strings.Contains(stderr, "ServiceUnavailable")):
		return objs, "The cluster's API server does not answer. It may still be starting."
	case code != 0:
		return objs, "kubectl could not read the cluster's Secrets."
	}
	if objs, err = stackPwParse(out); err != nil {
		return stackPwObjects{}, "The cluster's answer could not be read."
	}
	return objs, ""
}

// ---------------------------------------------------------------- what kubectl answered

type stackPwSecret struct {
	Name   string
	Labels map[string]string
	Vals   map[string]string
	Bad    []string // the keys whose value is not base64
}

type stackPwObjects struct {
	Secrets []stackPwSecret
	Pods    []k8sTargetPod
	CRs     []map[string]any
}

// stackPwParse sorts the items of a kubectl list by kind.
func stackPwParse(out string) (stackPwObjects, error) {
	var objs stackPwObjects
	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return objs, err
	}
	for _, raw := range list.Items {
		var kind struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(raw, &kind); err != nil {
			return objs, err
		}
		switch kind.Kind {
		case "Secret":
			var r k3dRawObject
			if err := json.Unmarshal(raw, &r); err != nil {
				return objs, err
			}
			s := stackPwSecret{Name: r.Metadata.Name, Labels: r.Metadata.Labels, Vals: map[string]string{}}
			for _, k := range sortedKeysOf(r.Data) {
				b, err := base64.StdEncoding.DecodeString(r.Data[k])
				if err != nil {
					s.Bad = append(s.Bad, k)
					continue
				}
				s.Vals[k] = string(b)
			}
			objs.Secrets = append(objs.Secrets, s)
		case "Pod":
			var p k8sTargetPod
			if err := json.Unmarshal(raw, &p); err != nil {
				return objs, err
			}
			objs.Pods = append(objs.Pods, p)
		default:
			var cr map[string]any
			if err := json.Unmarshal(raw, &cr); err != nil {
				return objs, err
			}
			objs.CRs = append(objs.CRs, cr)
		}
	}
	return objs, nil
}

func (o stackPwObjects) secret(name string) (stackPwSecret, bool) {
	i := slices.IndexFunc(o.Secrets, func(s stackPwSecret) bool { return s.Name == name })
	if i < 0 {
		return stackPwSecret{}, false
	}
	return o.Secrets[i], true
}

// value is one value of a Secret, or why there is none.
func (o stackPwObjects) value(ns, name, key string) (val, why string) {
	s, ok := o.secret(name)
	switch {
	case !ok:
		return "", "no Secret " + ns + "/" + name
	case slices.Contains(s.Bad, key):
		return "", key + " in the Secret " + ns + "/" + name + " is not valid base64"
	case s.Vals[key] == "":
		return "", "no " + key + " in the Secret " + ns + "/" + name
	}
	return s.Vals[key], ""
}

func (o stackPwObjects) cr(ns, name string) map[string]any {
	for _, cr := range o.CRs {
		if opdDoStr(cr, "metadata", "name") == name && opdDoStr(cr, "metadata", "namespace") == ns {
			return cr
		}
	}
	return nil
}

// ---------------------------------------------------------------- one database's accounts

// stackPwDatabase is one database cluster an operator runs.
type stackPwDatabase struct {
	Op        string // as in opdDoCRs, "everest" for one OpenEverest made
	Engine    string // pxc | ps | psmdb | pg | pgo | cnpg
	NS, Name  string
	CR        map[string]any // nil when it is not there
	Container string         // the server node's, for the commands
	ProxySQL  bool           // it has a ProxySQL in front
	AppSecret string         // cnpg: the application's Secret, as recorded
}

// accounts are the database's accounts from its Secrets, and a note when something is missing.
func (d stackPwDatabase) accounts(objs stackPwObjects) ([]stackPwAccount, string) {
	switch d.Engine {
	case "pg", "pgo":
		return d.pgAccounts(objs)
	case "cnpg":
		return d.cnpgAccounts(objs)
	case "pxc", "ps", "psmdb":
	default:
		return []stackPwAccount{}, "DBCanvas does not know where this database keeps its passwords."
	}
	name := (&opdDoFacts{Op: d.Op, Name: d.Name, CR: d.CR}).usersSecret()
	sec, ok := objs.secret(name)
	if !ok {
		return []stackPwAccount{}, "The Secret " + d.NS + "/" + name + " is not in the cluster. The database may still be being created, or was deleted."
	}
	var out []stackPwAccount
	if d.Engine == "psmdb" {
		out = d.mongoAccounts(sec, objs)
	} else {
		out = d.mysqlAccounts(sec, objs)
	}
	declared, left := d.declaredAccounts(objs, out)
	out, note := stackPwAnswer(append(out, declared...), d.NS, sec)
	return out, stackPwLeftOut(note, left)
}

// declaredAccounts are the users in the custom resource's spec.users, which the Percona operators
// for MySQL and MongoDB create in the database, and why some of them are left out. have are the
// system accounts: the operators refuse a user with such a name. OpenEverest writes the spec of its
// clusters itself and has no such list, so there is nothing to look for there.
func (d stackPwDatabase) declaredAccounts(objs stackPwObjects, have []stackPwAccount) (out []stackPwAccount, left []string) {
	users, _ := opdAt(d.CR, "spec", "users").([]any)
	done := map[string]bool{}
	for _, a := range have {
		done[a.User] = true
	}
	for _, u := range users {
		user := opdDoStr(u, "name")
		if user == "" || done[user] {
			continue
		}
		auth := ""
		if d.Engine == "psmdb" {
			if auth = orDefault(opdDoStr(u, "db"), "admin"); auth == "$external" {
				continue // LDAP, Kerberos or a certificate says who this is
			}
		}
		done[user] = true
		name, key := opdDoStr(u, "passwordSecretRef", "name"), orDefault(opdDoStr(u, "passwordSecretRef", "key"), "password")
		if name == "" { // the operator then makes the password
			if d.Engine == "ps" {
				name = stackPwPSUserSecret(d.Name, user)
			} else {
				name, key = d.Name+"-custom-user-secret", user
			}
		}
		pass, why := objs.value(d.NS, name, key)
		if why != "" {
			left = append(left, user+" ("+why+")")
			continue
		}
		acc := stackPwAccount{User: user, Password: pass, From: d.NS + "/" + name}
		if d.Engine == "psmdb" {
			roles, _ := opdAt(u, "roles").([]any)
			var dbs []string
			for _, r := range roles {
				dbs = append(dbs, opdDoStr(r, "db"))
			}
			acc.Use = stackPwOnDBs(dbs)
			if auth != "admin" {
				acc.Use += "; signs in on database " + auth
			}
			acc.Command = d.mongosh(objs, user, auth)
		} else {
			dbs, _ := opdAt(u, "dbs").([]any)
			names := make([]string, len(dbs))
			for i := range dbs {
				names[i], _ = dbs[i].(string)
			}
			acc.Use = stackPwOnDBs(names)
			// The command connects from inside the pod, which a user of other hosts cannot do.
			if hosts, _ := opdAt(u, "hosts").([]any); len(hosts) == 0 || slices.Contains(hosts, any("%")) || slices.Contains(hosts, any("localhost")) {
				acc.Command = d.mysql(objs, user)
			}
		}
		out = append(out, acc)
	}
	return out, left
}

// stackPwPSUserSecret is the Secret the operator for MySQL (PS) makes for a user without one: its
// DefaultCustomUserSecretName. A name Kubernetes would refuse is reduced and told apart by a hash.
func stackPwPSUserSecret(cluster, user string) string {
	if name := cluster + "-user-" + user; len(name) <= 253 && k3dDNSSubdomain.MatchString(name) {
		return name
	}
	h := fnv.New32()
	h.Write([]byte(user))
	return fmt.Sprintf("%s-user-%s-%d", cluster, strings.Trim(stackPwNotInName.ReplaceAllString(strings.ToLower(user), "-"), "-"), h.Sum32())
}

var stackPwNotInName = regexp.MustCompile(`[^a-z0-9-]+`)

// stackPwOnDBs says which databases an application's user is for, when that is short.
func stackPwOnDBs(dbs []string) string {
	var names []string
	for _, db := range dbs {
		if db != "" && !slices.Contains(names, db) {
			names = append(names, db)
		}
	}
	if len(names) == 0 || len(names) > 3 {
		return "applications"
	}
	return "applications, on " + strings.Join(names, ", ")
}

// stackPwLeftOut adds the declared users that are not listed to a note.
func stackPwLeftOut(note string, left []string) string {
	if len(left) == 0 {
		return note
	}
	return strings.TrimSpace(note + " Left out: " + strings.Join(left, ", ") + ".")
}

// stackPwAnswer adds the note to the accounts that were read from secs.
func stackPwAnswer(out []stackPwAccount, ns string, secs ...stackPwSecret) ([]stackPwAccount, string) {
	for _, s := range secs {
		if len(s.Bad) > 0 {
			return append([]stackPwAccount{}, out...), "Some values in the Secret " + ns + "/" + s.Name + " are not valid base64 and are left out: " + strings.Join(s.Bad, ", ") + "."
		}
	}
	if len(out) == 0 {
		return []stackPwAccount{}, "No account was found in the Secrets of " + ns + ". The database may still be being created."
	}
	return out, ""
}

func (d stackPwDatabase) mysqlAccounts(sec stackPwSecret, objs stackPwObjects) []stackPwAccount {
	var out []stackPwAccount
	add := func(user, use string) {
		out = append(out, stackPwAccount{User: user, Password: sec.Vals[user], Use: use, Internal: user != "root", From: d.NS + "/" + sec.Name,
			Command: d.mysql(objs, user)})
	}
	known := k8sSecretAccounts(d.Engine, sec.Vals)
	for _, c := range known {
		add(c.User, c.What)
	}
	// The accounts of Run as leave out some that only the operator signs in with.
	for _, u := range sortedKeysOf(opdMySQLUsers) {
		if u != "proxyadmin" && sec.Vals[u] != "" && !slices.ContainsFunc(known, func(c k8sCred) bool { return c.User == u }) {
			add(u, opdMySQLUsers[u])
		}
	}
	// The Secret has this key without ProxySQL too, where it opens nothing.
	proxy, in := d.pod(objs.Pods, false, "proxysql")
	if sec.Vals["proxyadmin"] != "" && (d.ProxySQL || proxy != "") {
		out = append(out, stackPwAccount{User: "proxyadmin", Password: sec.Vals["proxyadmin"], Use: "ProxySQL's administrator", From: d.NS + "/" + sec.Name,
			Command: d.command(proxy, in, nil, "mysql", "--no-defaults", "-h127.0.0.1", "-P6032", "--protocol=tcp", "-u", "proxyadmin", "-p")})
	}
	return out
}

func (d stackPwDatabase) mongoAccounts(sec stackPwSecret, objs stackPwObjects) []stackPwAccount {
	var out []stackPwAccount
	add := func(key, user, pass, use string) {
		out = append(out, stackPwAccount{User: user, Password: pass, Use: use, From: d.NS + "/" + sec.Name,
			Internal: key != "MONGODB_DATABASE_ADMIN" && key != "MONGODB_USER_ADMIN",
			Command:  d.mongosh(objs, user, "admin")})
	}
	done := map[string]bool{}
	for _, u := range k8sSystemUsers["mongodb"] {
		key := strings.TrimSuffix(u.User, "_USER")
		done[key] = true
		if sec.Vals[u.User] != "" && sec.Vals[u.Pass] != "" {
			add(key, sec.Vals[u.User], sec.Vals[u.Pass], u.What)
		}
	}
	for _, k := range sortedKeysOf(sec.Vals) {
		key, ok := strings.CutSuffix(k, "_PASSWORD")
		if ok && strings.HasPrefix(key, "MONGODB_") && !done[key] && sec.Vals[k] != "" && sec.Vals[key+"_USER"] != "" {
			add(key, sec.Vals[key+"_USER"], sec.Vals[k], orDefault(opdMongoUsers[key], "the operator itself"))
		}
	}
	return out
}

// pgAccounts: both PostgreSQL operators keep one Secret for each user, those added later too, and
// label it. The name is taken as well, for a Secret made before the operator has labelled it.
func (d stackPwDatabase) pgAccounts(objs stackPwObjects) ([]stackPwAccount, string) {
	const labelCluster = "postgres-operator.crunchydata.com/cluster"
	own := ""
	if d.Op == "everest" {
		own = (&opdDoFacts{Op: d.Op, Name: d.Name, CR: d.CR}).usersSecret()
	}
	pod, container := d.pod(objs.Pods, true, "database")
	var out []stackPwAccount
	var read []stackPwSecret
	for _, s := range objs.Secrets {
		role, prefix := s.Labels["postgres-operator.crunchydata.com/pguser"], d.Name+"-pguser-"
		cluster := s.Labels[labelCluster]
		if s.Name != own && !(cluster == d.Name && role != "") && !(cluster == "" && strings.HasPrefix(s.Name, prefix)) {
			continue
		}
		read = append(read, s)
		user := orDefault(s.Vals["user"], role)
		if user == "" && s.Name == own {
			user = "postgres" // the only user OpenEverest declares
		}
		if user == "" || s.Vals["password"] == "" {
			continue
		}
		out = append(out, stackPwAccount{User: user, Password: s.Vals["password"], Use: stackPwPGUse(user), From: d.NS + "/" + s.Name,
			Internal: user == "monitor" || user == "ccp_monitoring" || strings.HasPrefix(user, "_crunchy"),
			Command:  d.psql(pod, container, user, s.Vals["dbname"])})
	}
	slices.SortStableFunc(out, stackPwPGOrder)
	return stackPwAnswer(out, d.NS, read...)
}

// cnpgAccounts: the application's Secret, the superuser's, which is there only while the Cluster
// has enableSuperuserAccess, and those of the roles in spec.managed.roles.
func (d stackPwDatabase) cnpgAccounts(objs stackPwObjects) ([]stackPwAccount, string) {
	pod, container := d.pod(objs.Pods, true, "postgres")
	var out []stackPwAccount
	var read []stackPwSecret
	for _, name := range []string{
		orDefault(opdDoStr(d.CR, "spec", "superuserSecret", "name"), d.Name+"-superuser"),
		orDefault(opdDoStr(d.CR, "spec", "bootstrap", "initdb", "secret", "name"), orDefault(d.AppSecret, d.Name+"-app")),
	} {
		s, ok := objs.secret(name)
		if !ok {
			continue
		}
		read = append(read, s)
		user := orDefault(s.Vals["username"], s.Vals["user"])
		if user == "" || s.Vals["password"] == "" {
			continue
		}
		out = append(out, stackPwAccount{User: user, Password: s.Vals["password"], Use: stackPwPGUse(user), From: d.NS + "/" + s.Name,
			Command: d.psql(pod, container, user, s.Vals["dbname"])})
	}
	roles, _ := opdAt(d.CR, "spec", "managed", "roles").([]any)
	var left []string
	for _, r := range roles {
		user, name := opdDoStr(r, "name"), opdDoStr(r, "passwordSecret", "name")
		if user == "" || name == "" || opdDoStr(r, "ensure") == "absent" || opdDoStr(r, "disablePassword") == "true" ||
			slices.ContainsFunc(out, func(a stackPwAccount) bool { return a.User == user }) {
			continue
		}
		pass, why := objs.value(d.NS, name, "password")
		if s, _ := objs.secret(name); why == "" && strings.TrimSpace(s.Vals["username"]) != user {
			why = "username in the Secret " + d.NS + "/" + name + " is not " + user // CloudNativePG refuses it too
		}
		if why != "" {
			left = append(left, user+" ("+why+")")
			continue
		}
		// CloudNativePG drops the white space around it as well.
		acc := stackPwAccount{User: user, Password: strings.TrimSpace(pass), Use: stackPwPGUse(user), From: d.NS + "/" + name}
		if opdDoStr(r, "login") == "true" {
			acc.Command = d.psql(pod, container, user, "")
		} else {
			acc.Use += "; login is off for this role"
		}
		out = append(out, acc)
	}
	out, note := stackPwAnswer(out, d.NS, read...)
	return out, stackPwLeftOut(note, left)
}

func stackPwPGUse(user string) string {
	switch {
	case user == "postgres":
		return "administration"
	case user == "monitor" || user == "ccp_monitoring":
		return "monitoring"
	case strings.HasPrefix(user, "_crunchy"):
		return "the operator itself"
	}
	return "applications"
}

// stackPwPGOrder puts the administrator first and the rest by name.
func stackPwPGOrder(p, q stackPwAccount) int {
	if (p.User == "postgres") != (q.User == "postgres") {
		if p.User == "postgres" {
			return -1
		}
		return 1
	}
	return cmp.Compare(p.User, q.User)
}

// ---------------------------------------------------------------- the commands

// pod is a running pod of the database that has one of the containers, and that container; the
// primary when wanted and known.
func (d stackPwDatabase) pod(pods []k8sTargetPod, primary bool, containers ...string) (string, string) {
	pod, container := "", ""
	for _, p := range pods {
		l := p.Metadata.Labels
		// By label, not by name: one cluster's name can be the start of another's.
		cluster := l["app.kubernetes.io/instance"]
		switch d.Engine {
		case "pg", "pgo":
			cluster = l["postgres-operator.crunchydata.com/cluster"]
		case "cnpg":
			cluster = l["cnpg.io/cluster"]
		case "psmdb":
			// Config servers run mongod as well, and do not hold the data.
			if c := l["app.kubernetes.io/component"]; c != "" && c != "mongod" && c != "mongos" {
				continue
			}
		}
		if cluster != d.Name || p.Status.Phase != "Running" {
			continue
		}
		for _, c := range p.Spec.Containers {
			if !slices.Contains(containers, c.Name) {
				continue
			}
			role := orDefault(l["postgres-operator.crunchydata.com/role"], l["cnpg.io/instanceRole"])
			if primary && (role == "primary" || role == "master" || l["mysql.percona.com/primary"] == "true") {
				return p.Metadata.Name, c.Name
			}
			if pod == "" {
				pod, container = p.Metadata.Name, c.Name
			}
		}
	}
	return pod, container
}

func (d stackPwDatabase) mysql(objs stackPwObjects, user string) string {
	pod, container := d.pod(objs.Pods, d.Engine == "ps", "pxc", "mysql")
	return d.command(pod, container, []string{user}, "mysql", "-u", user, "-p")
}

// mongosh asks for the password when it is given a user and none.
func (d stackPwDatabase) mongosh(objs stackPwObjects, user, auth string) string {
	if strings.EqualFold(opdDoStr(d.CR, "spec", "tls", "mode"), "requireTLS") {
		return "" // the server then asks for a client certificate, which no pod has as one file
	}
	pod, container := d.pod(objs.Pods, false, "mongos")
	if pod == "" {
		pod, container = d.pod(objs.Pods, false, "mongod")
	}
	return d.command(pod, container, []string{user, auth}, "mongosh", "-u", user, "--authenticationDatabase", auth)
}

// psql goes over TCP: on the socket PostgreSQL takes the operating system's user, not a password.
func (d stackPwDatabase) psql(pod, container, user, db string) string {
	if db == "" || db == "*" { // CloudNativePG writes * for the superuser
		db = "postgres"
	}
	return d.command(pod, container, []string{user, db}, "psql", "-h", "127.0.0.1", "-U", user, "-d", db, "-W")
}

// stackPwPlain is a word every shell takes as it is, Windows' included, and no program as a flag.
var stackPwPlain = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.@-]*$`)

// command runs a client in a pod from the user's own computer, where there is Docker but not
// necessarily kubectl or a way to the API server: the server node has both. names are the words of
// argv that came from the cluster. Empty when there is no pod to run it in, or a name would need
// quoting, which differs between shells.
func (d stackPwDatabase) command(pod, container string, names []string, argv ...string) string {
	for _, w := range append([]string{d.Container, d.NS, pod, container}, names...) {
		if !stackPwPlain.MatchString(w) {
			return ""
		}
	}
	return fmt.Sprintf("docker exec -it %s kubectl -n %s exec -it %s -c %s -- %s", d.Container, d.NS, pod, container, strings.Join(argv, " "))
}
