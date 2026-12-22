package main

// Database Explorer — Across members: the members that have no connection of their own in the tree.
//
// Three kinds: a sharded cluster's config servers, which hold its metadata and are opened here for
// reading only; the pods an operator runs, which have an address inside Kubernetes alone; and the
// members of another cluster that a replication line joins to this one. Each resolves like any
// other connection (dexResolve), against the stack as it is now.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
)

// ---------------------------------------------------------------- config servers

const (
	dexConfigNote    = "a config server: it holds the cluster's own metadata"
	dexConfigWarning = "This is a config server. It holds the cluster's own metadata: which shards there are, and which has which part of each collection. It is read-only here, because a change made to it by hand can lose data."
)

// dexConfigTargets are the config servers of a stack's sharded clusters.
func (a *App) dexConfigTargets(st Stack) []dexTarget {
	doc := buildDoc(st)
	domain := envOr("DOMAIN", "example.net")
	hosts := stackHostnames(doc)
	var out []dexTarget
	mk := func(ref dexRef, n designNode, dep Deployment, label, kind, host, user, pass string, port int) dexTarget {
		return dexTarget{Stack: st, DialNodeID: n.ID, ContainerID: dep.ContainerID, Port: port, User: user, Pass: pass, AuthDB: "admin",
			Conn: dexConnection{ID: ref.String(), StackID: st.ID, StackName: st.Name, NodeID: n.ID, Label: label, Engine: dexMongoDB, Kind: kind,
				Product: scProductLabel(kind), Group: dexGroupMongo, Role: "config", Host: host, Port: port, Status: "running", ReadOnly: true, Warning: dexConfigWarning,
				User: user, Note: dexConfigNote, Transport: "network", Caps: dexCapsFor(dexMongoDB, true)}}
	}
	for _, n := range doc.Nodes {
		if n.Type != "aio" && scEngineOf(n.Type) != dexMongoDB {
			continue
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			continue
		}
		if n.Type == "aio" {
			for _, m := range aioRuntimeInstances(dep) {
				if !m.Ready || m.Role != "config" || aioEngineForKind(m.Kind) != dexMongoDB {
					continue
				}
				_, port, user, pass := aioInstanceCreds(dep, m)
				out = append(out, mk(dexRef{StackID: st.ID, Shape: dexShapeAIO, Target: n.ID, Extra: m.Inst}, n, dep, aioTargetLabel(n.Label, m), m.Kind, fqdnOf(m.Inst, domain), user, pass, port))
			}
			continue
		}
		p := scProbe(dep)
		user, pass, ok := a.dexCredentials(dexMongoDB, dep)
		if p.Role != "config" || !ok {
			continue
		}
		label := n.Label
		if f := frameByID(doc, n.FrameID); f.ID != "" {
			label = f.Label + " · " + label
		}
		t := mk(dexRef{StackID: st.ID, Shape: dexShapeNode, Target: n.ID}, n, dep, label, n.Type, firstNonEmpty(p.FQDN, fqdnOf(hosts[n.ID], domain)), user, pass, mongoPort)
		t.ReplicaSet, t.TLSVerify, t.Conn.Version = p.ReplSet, p.GenerateCert, p.major()
		out = append(out, t)
	}
	return out
}

// dexHiddenTarget resolves an id that the tree does not list.
func (a *App) dexHiddenTarget(ctx context.Context, st Stack, ref dexRef) (dexTarget, error) {
	if name, ok := strings.CutPrefix(ref.Extra, dexPodPrefix); ok && ref.Shape == dexShapeK8s {
		return a.dexPodTarget(ctx, st, ref.Target, name)
	}
	if ref.Shape == dexShapeNode || ref.Shape == dexShapeAIO {
		for _, t := range a.dexConfigTargets(st) {
			if t.Conn.ID == ref.String() {
				return t, nil
			}
		}
	}
	return dexTarget{}, fmt.Errorf("connection not found — the node may have been stopped or removed")
}

// ---------------------------------------------------------------- Kubernetes pods

// dexPodPrefix marks a pod in a connection id: a Service's name cannot have a dot in it.
const dexPodPrefix = "pod."

// dexPod is one database pod of an operator's cluster.
type dexPod struct {
	k8sTargetPod
	Status struct {
		Phase      string `json:"phase"`
		PodIP      string `json:"podIP"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

func (p dexPod) ready() bool {
	for _, c := range p.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True" && p.Status.PodIP != ""
		}
	}
	return false
}

// dexPodRole says what a pod is to its cluster: a data member, a router, a config server, or ""
// for one that holds no database (a proxy, a backup, an operator). The labels are each operator's.
func dexPodRole(engine, cr string, l map[string]string) (role, set string) {
	comp := l["app.kubernetes.io/component"]
	switch engine {
	case dexPostgres:
		if l["cnpg.io/cluster"] == cr && (l["cnpg.io/podRole"] == "instance" || l["cnpg.io/podRole"] == "" && l["cnpg.io/instanceName"] != "") {
			return "member", ""
		}
		if l["postgres-operator.crunchydata.com/cluster"] == cr && l["postgres-operator.crunchydata.com/data"] == "postgres" && l["postgres-operator.crunchydata.com/instance"] != "" {
			return "member", ""
		}
	case dexMySQL:
		if l["app.kubernetes.io/instance"] == cr && (comp == "pxc" || comp == "mysql" || comp == "database") {
			return "member", ""
		}
	case dexMongoDB:
		if l["app.kubernetes.io/instance"] != cr {
			return "", ""
		}
		switch comp {
		case "mongod", "nonVoting", "hidden":
			return "member", l["app.kubernetes.io/replset"]
		case "mongos":
			return "router", ""
		case "cfg":
			return "config", l["app.kubernetes.io/replset"]
		}
	}
	return "", ""
}

// dexPodProxy says which proxy with users of its own a pod is, "" for none. HAProxy and MySQL Router
// keep no list.
func dexPodProxy(engine, cr string, l map[string]string) string {
	switch {
	case engine == dexMySQL && l["app.kubernetes.io/instance"] == cr && l["app.kubernetes.io/component"] == "proxysql":
		return "proxysql"
	case engine == dexPostgres && l["postgres-operator.crunchydata.com/cluster"] == cr && l["postgres-operator.crunchydata.com/role"] == "pgbouncer":
		return "pgbouncer"
	case engine == dexPostgres && l["cnpg.io/podRole"] == "pooler" && (l["cnpg.io/cluster"] == cr || l["cnpg.io/cluster"] == "" && strings.HasPrefix(l["cnpg.io/poolerName"], cr+"-")):
		return "pgbouncer"
	}
	return ""
}

type dexPodList struct {
	at   time.Time
	pods []dexPod
}

var dexPodCache = struct {
	sync.Mutex
	m map[string]dexPodList
}{m: map[string]dexPodList{}}

// dexPods lists a namespace's pods. A fan over the members resolves each of them, so the list is
// kept for a moment.
func (a *App) dexPods(ctx context.Context, serverID, ns string) ([]dexPod, error) {
	key := serverID + " " + ns
	dexPodCache.Lock()
	c, ok := dexPodCache.m[key]
	dexPodCache.Unlock()
	if ok && time.Since(c.at) < 5*time.Second {
		return c.pods, nil
	}
	out, err := a.kubectl(withEngine(ctx, a.docker), serverID, "-n", ns, "get", "pods", "-o", "json")
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []dexPod `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, err
	}
	sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Metadata.Name < list.Items[j].Metadata.Name })
	dexPodCache.Lock()
	dexPodCache.m[key] = dexPodList{time.Now(), list.Items}
	dexPodCache.Unlock()
	return list.Items, nil
}

func dexPodPort(engine string) int {
	return map[string]int{dexMySQL: 3306, dexPostgres: 5432, dexMongoDB: 27017}[engine]
}

// dexPodCluster is the cluster an operator runs behind t, its pods as members.
func (a *App) dexPodCluster(ctx context.Context, t dexTarget, c dexCluster) dexCluster {
	e := t.K8s
	if e == nil {
		c.Why = "This connection is not part of a cluster."
		return c
	}
	pods, err := a.dexPods(ctx, e.ServerID, e.Namespace)
	if err != nil {
		c.Why = "The pods of this cluster could not be listed: " + err.Error()
		return c
	}
	c.pods = e
	dexPodMembers(&c, t.Stack.ID, *e, pods)
	c.explain()
	return c
}

func dexPodMembers(c *dexCluster, stack int64, e k8sEndpoint, pods []dexPod) {
	c.Name, c.Kind, c.MultiWriter = e.CRName, "k8s-"+e.Operator, e.Operator == "pxc"
	for _, p := range pods {
		role, set := dexPodRole(e.Engine, e.CRName, p.Metadata.Labels)
		if role == "" {
			if dexPodProxy(e.Engine, e.CRName, p.Metadata.Labels) != "" {
				c.Proxies++
			}
			continue
		}
		if !p.ready() {
			c.Absent = append(c.Absent, dexAbsent{Label: p.Metadata.Name, Why: "not ready"})
			continue
		}
		c.Sharded = c.Sharded || role != "member"
		c.Members = append(c.Members, dexMember{
			ID:     dexRef{StackID: stack, Shape: dexShapeK8s, Target: e.FrameID, Extra: dexPodPrefix + p.Metadata.Name}.String(),
			NodeID: e.FrameID, Label: p.Metadata.Name, Host: p.Metadata.Name, Set: set, Router: role == "router", Config: role == "config", Hidden: true,
		})
	}
	if !c.Sharded {
		for i := range c.Members {
			c.Members[i].Set = ""
		}
	}
}

// dexPodTarget is one pod as a connection. It takes the account of the endpoint the operator
// publishes for the cluster, and is dialled from inside the cluster (dexPodDial).
func (a *App) dexPodTarget(ctx context.Context, st Stack, frame, name string) (dexTarget, error) {
	gone := fmt.Errorf("connection not found — the pod may have been replaced")
	var from *k8sEndpoint
	for _, e := range a.k8sStackEndpoints(ctx, st) {
		// The superuser's endpoint rather than a pooler's, which knows the application's roles only.
		if e.FrameID == frame && (from == nil || dexProxyKind(from.Kind) == "pgbouncer" && dexProxyKind(e.Kind) != "pgbouncer") {
			from = &e
		}
	}
	if from == nil {
		return dexTarget{}, gone
	}
	pods, err := a.dexPods(ctx, from.ServerID, from.Namespace)
	if err != nil {
		return dexTarget{}, err
	}
	for _, p := range pods {
		role, _ := dexPodRole(from.Engine, from.CRName, p.Metadata.Labels)
		if p.Metadata.Name != name || role == "" || !p.ready() {
			continue
		}
		ep := *from
		ep.Pod, ep.Container, ep.Service = name, k8sClientContainer(p.k8sTargetPod, from.Engine), dexPodPrefix+name
		ep.Addr, ep.Port, ep.Kind, ep.Why = p.Status.PodIP, dexPodPort(from.Engine), "pod", ""
		ro := role == "config"
		return dexTarget{Stack: st, DialNodeID: frame, K8s: &ep, PodVia: from.ServerID, Port: ep.Port, User: ep.User, Pass: ep.Pass, AuthDB: ep.AuthDB,
			ExecContainer: ep.ServerID,
			Conn: dexConnection{ID: dexRef{StackID: st.ID, Shape: dexShapeK8s, Target: frame, Extra: dexPodPrefix + name}.String(),
				StackID: st.ID, StackName: st.Name, NodeID: frame, Label: name, Engine: ep.Engine, Kind: "k8s-pod", Product: k3dOperatorLabel(ep.Operator),
				Group: dexGroupK8s, Role: role, Host: name, Port: ep.Port, Status: "running", ReadOnly: ro, User: ep.User, Transport: "network",
				Caps: dexCapsFor(ep.Engine, ro)}}, nil
	}
	return dexTarget{}, gone
}

// dexPodDial is the dialer for a pod, nil for anything else. A pod's address exists inside the
// Kubernetes network, so the connection goes through the k3s server container, whatever the host.
func (a *App) dexPodDial(t dexTarget) dialFunc {
	if t.PodVia == "" {
		return nil
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		return a.relayVia(ctx, t.PodVia, host, port, addr)
	}
}

// dexPodNet registers a pod's dialer with the MySQL driver and returns its name.
func dexPodNet(t dexTarget, d dialFunc) string {
	name := "dbcanvas-pod-" + t.PodVia
	mysql.RegisterDialContext(name, func(ctx context.Context, addr string) (net.Conn, error) { return d(ctx, "tcp", addr) })
	return name
}

// ---------------------------------------------------------------- replication lines

// dexLinks follows the replication lines of a design from one node or cluster to the nodes and
// frames that are joined to it, each with how. Lines end on a node for MySQL and on a frame for
// Patroni.
func dexLinks(doc designDoc, start string) (joined map[string]string) {
	joined = map[string]string{}
	unit, label := map[string]string{}, map[string]string{}
	for _, f := range doc.Frames {
		unit[f.ID], label[f.ID] = f.ID, f.Label
	}
	for _, n := range doc.Nodes {
		unit[n.ID], label[n.ID] = firstNonEmpty(n.FrameID, n.ID), n.Label
	}
	seen, queue := map[string]bool{start: true}, []string{start}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, e := range doc.Edges {
			from, to := unit[e.From.Node], unit[e.To.Node]
			if !isReplEdge(e) || from == "" || to == "" || from == to || from != at && to != at {
				continue
			}
			next, how := to, "replicates from "+label[e.From.Node]
			if to == at {
				next, how = from, "the source of "+label[e.To.Node]
			}
			if e.Type == "bidir" {
				how = "replicates both ways between " + label[e.From.Node] + " and " + label[e.To.Node]
			}
			if !seen[next] {
				seen[next], joined[next] = true, how
				queue = append(queue, next)
			}
		}
	}
	return joined
}

// ---------------------------------------------------------------- a shard, opened directly

// A shard keeps its own users. The administrator is made on the config servers, and reaches a shard
// through mongos only, so a connection straight to a shard's member takes the account that was made
// on the shard itself: which one depends on what the cluster was deployed with.

// dexShardAs remembers the account that worked on a node, by its container.
var dexShardAs sync.Map // container id → account name

func dexIsShard(t dexTarget) bool {
	return t.Conn.Engine == dexMongoDB && t.K8s == nil && t.Conn.Kind == "psmdb" && t.Conn.Role == "member"
}

// dexShardAccounts are the accounts to try on a shard's member, the one that worked before first, then
// the one that may do most.
func dexShardAccounts(t dexTarget, held []dexHeldAccount) []dexHeldAccount {
	was, _ := dexShardAs.Load(t.ContainerID)
	var out []dexHeldAccount
	add := func(want func(h dexHeldAccount) bool) {
		for _, h := range held {
			if want(h) && !slices.ContainsFunc(out, func(x dexHeldAccount) bool { return x.Name == h.Name }) {
				out = append(out, h)
			}
		}
	}
	add(func(h dexHeldAccount) bool { return h.Name == was })
	add(func(h dexHeldAccount) bool { return h.Name == t.User })
	// On MongoDB 8 a shard answers a read of data only to an account that may work on shards
	// directly, which PMM's may; the MClusterAdmin accounts read data on earlier versions.
	for _, what := range []string{dexHeldPMM, dexHeldMCA, dexHeldMCARead, dexHeldPBM} {
		add(func(h dexHeldAccount) bool { return h.What == what })
	}
	return out
}

// dexShardMay says what an account made on a shard can do there.
func dexShardMay(what string) string {
	switch what {
	case dexHeldPMM:
		return "it reads data, indexes and the server's state, and writes nothing"
	case dexHeldMCA, dexHeldMCARead:
		return "it reads the server's state, settings and activity; MongoDB 8 refuses it the data on a shard, which earlier versions let it read"
	case dexHeldPBM:
		return "it is the backup account, and reads the server's state"
	}
	return ""
}

// dexShardTarget puts the account that is known to work on a shard's member into its target.
func dexShardTarget(t dexTarget, dep Deployment) dexTarget {
	if !dexIsShard(t) {
		return t
	}
	t.Conn.Note = "a member of the shard " + t.ReplicaSet + ", which holds that shard's part of the data"
	was, _ := dexShardAs.Load(t.ContainerID)
	for _, h := range dexHeldFrom(dexMongoDB, dep.Secrets) {
		if h.Name == was && h.Name != t.User {
			t.User, t.Pass, t.Conn.User = h.Name, h.pass, h.Name
			t.Conn.Note += ". It is opened as " + h.Name + ", made on the shard itself: " + dexShardMay(h.What)
			break
		}
	}
	return t
}

// dexOpenShard opens a shard's member with the first account that it knows.
func (a *App) dexOpenShard(ctx context.Context, t dexTarget) (dexAdapter, error) {
	dep, err := a.store.GetDeployment(t.Conn.StackID, t.DialNodeID)
	if err != nil {
		return nil, err
	}
	held := dexHeldFrom(dexMongoDB, dep.Secrets)
	if admin, _, _ := a.dexCredentials(dexMongoDB, dep); t.User != admin {
		if was, _ := dexShardAs.Load(t.ContainerID); was != t.User {
			// Run as: the account that was asked for, or none.
			held = slices.DeleteFunc(held, func(h dexHeldAccount) bool { return h.Name != t.User })
		}
	}
	var first error
	for _, h := range dexShardAccounts(t, held) {
		x := t
		x.User, x.Pass = h.Name, h.pass
		ad, err := a.dexDialMongo(ctx, x)
		if err == nil {
			if len(held) > 1 {
				dexShardAs.Store(t.ContainerID, h.Name)
			}
			ad.user = h.Name
			return ad, nil
		}
		if !dexAuthFailed(err) {
			return nil, err
		}
		if first == nil {
			first = err
		}
	}
	msg := "This shard has no account DBCanvas knows. The administrator is kept on the config servers and reaches a shard through mongos. This cluster was deployed before DBCanvas made it on every shard as well: open the shard through mongos, or deploy the cluster anew."
	e := &dexError{Engine: dexMongoDB, Code: "18", Name: "AuthenticationFailed", Message: msg, Display: msg}
	if first != nil {
		e.Detail = first.Error()
	}
	return nil, e
}

func dexAuthFailed(err error) bool {
	s := err.Error()
	return strings.Contains(s, "AuthenticationFailed") || strings.Contains(s, "auth error") || strings.Contains(s, "Authentication failed")
}

// ---------------------------------------------------------------- a Sentinel group

// dexSentinelKind is a group of one Valkey primary and its replicas that Sentinel watches: not a
// cluster, so one address takes everything, and it is the primary's.
const dexSentinelKind = "valkeysentinel"

type dexSentinelSeen struct {
	at   time.Time
	node string
}

var dexSentinelCache = struct {
	sync.Mutex
	m map[string]dexSentinelSeen
}{m: map[string]dexSentinelSeen{}}

// dexSentinelPrimary points a group's connection at its primary as it is now. The Sentinels are
// asked, as an application's driver would; when none answers, the servers are asked for their role.
func (a *App) dexSentinelPrimary(ctx context.Context, t dexTarget) dexTarget {
	doc := buildDoc(t.Stack)
	ref, err := dexParseID(t.Conn.ID)
	frame := frameByID(doc, ref.Target)
	if err != nil || frame.ID == "" {
		return t
	}
	hosts, domain := stackHostnames(doc), envOr("DOMAIN", "example.net")
	var ms []dexGroupServer
	for _, n := range doc.Nodes {
		dep, err := a.store.GetDeployment(t.Stack.ID, n.ID)
		if n.FrameID == frame.ID && err == nil && dep.State == DeployRunning && dep.ContainerID != "" {
			ms = append(ms, dexGroupServer{n.ID, dep.ContainerID, fqdnOf(hosts[n.ID], domain), valkeyPasswordFor(dep)})
		}
	}
	at := func(m dexGroupServer) dexTarget {
		x := t
		x.DialNodeID, x.ContainerID, x.Pass = m.node, m.container, m.pass
		x.Conn.NodeID, x.Conn.Host = m.node, m.fqdn
		return x
	}
	dexSentinelCache.Lock()
	seen := dexSentinelCache.m[t.Conn.ID]
	dexSentinelCache.Unlock()
	for _, m := range ms {
		if m.node == seen.node && time.Since(seen.at) < 2*time.Second {
			return at(m)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ask := func(m dexGroupServer, port int, cmd ...string) (dexRESPValue, bool) {
		one, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer stop()
		x := at(m)
		x.Port = port
		addr, err := a.dexNodeAddr(one, x)
		if err != nil {
			return dexRESPValue{}, false
		}
		c, err := dexRESPDial(one, a.stackNodeDial(t.Conn.StackID, m.container), addr, m.pass, 0)
		if err != nil {
			return dexRESPValue{}, false
		}
		defer c.Close()
		v, err := c.do(one, cmd...)
		return v, err == nil && v.Kind != dexRESPError
	}
	if m, ok := dexPickPrimary(ms, valkeySentinelName(frame), ask, func(m dexGroupServer) string { addr, _ := a.dexNodeAddr(ctx, at(m)); return addr }); ok {
		dexSentinelCache.Lock()
		dexSentinelCache.m[t.Conn.ID] = dexSentinelSeen{time.Now(), m.node}
		dexSentinelCache.Unlock()
		return at(m)
	}
	return t
}

// dexGroupServer is one server of a Sentinel group.
type dexGroupServer struct{ node, container, fqdn, pass string }

// dexPickPrimary asks each Sentinel in turn who the primary is, by host name or by address, and then
// the servers themselves.
func dexPickPrimary(ms []dexGroupServer, name string, ask func(m dexGroupServer, port int, cmd ...string) (dexRESPValue, bool), addr func(m dexGroupServer) string) (dexGroupServer, bool) {
	for _, s := range ms {
		v, ok := ask(s, valkeySentinelPort, "SENTINEL", "GET-MASTER-ADDR-BY-NAME", name)
		if !ok || len(v.Items) == 0 {
			continue
		}
		host := v.Items[0].text()
		for _, m := range ms {
			if dexSameHost(m.fqdn, host) || strings.HasPrefix(addr(m), host+":") {
				return m, true
			}
		}
	}
	for _, m := range ms {
		if v, ok := ask(m, valkeyPort, "ROLE"); ok && len(v.Items) > 0 && v.Items[0].text() == "master" {
			return m, true
		}
	}
	return dexGroupServer{}, false
}
