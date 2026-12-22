package main

// Database Explorer — what stands between a connection and the server that answers it: a proxy on
// the canvas, one an operator runs in Kubernetes, one inside an All-in-One node, or a Kubernetes
// Service with several pods behind it.
//
// An id, a KILL or a file belongs to one server, so whatever goes beside a session (its waits,
// Cancel, what its transaction holds) is opened on that server itself: dexServersBehind lists the
// candidates and dexMemberByServer picks the one that calls itself what the session was told.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
)

// dexProxyKind is the proxy a connection's kind names, without what an endpoint adds to it
// ("haproxy-read", "k8s-proxysql", "k8s-pgbouncer-app"): proxysql, pgbouncer, haproxy, router, or
// "" for none.
func dexProxyKind(kind string) string {
	k, _, _ := strings.Cut(strings.TrimPrefix(kind, "k8s-"), "-")
	switch k {
	case "proxysql", "pgbouncer", "haproxy", "router":
		return k
	}
	return ""
}

var dexProxyNames = map[string]string{"proxysql": "ProxySQL", "pgbouncer": "PgBouncer", "haproxy": "HAProxy", "router": "MySQL Router"}

func (t dexTarget) proxy() string { return dexProxyKind(t.Conn.Kind) }

// pooled says the server can change while the client's connection stays.
func (t dexTarget) pooled() bool { return t.proxy() == "proxysql" || t.proxy() == "pgbouncer" }

// service says the connection is a Kubernetes Service's, which puts each new one on a pod of its choice.
func (t dexTarget) service() bool {
	return t.K8s != nil && t.PodVia == "" && t.proxy() == "" && (t.Conn.Engine == dexMySQL || t.Conn.Engine == dexPostgres)
}

// dexThroughProxy says the server that answers need not be the one a new connection reaches.
func dexThroughProxy(t dexTarget) bool { return t.proxy() != "" || t.service() }

// dexAIOInst is the instance an All-in-One connection names, "" for any other. A proxy's ports are
// "<instance>.write" and "<instance>.read": an instance's name has no dot in it.
func dexAIOInst(t dexTarget) (inst, port string) {
	ref, err := dexParseID(t.Conn.ID)
	if err != nil || ref.Shape != dexShapeAIO {
		return "", ""
	}
	inst, port, _ = strings.Cut(ref.Extra, ".")
	return inst, port
}

// dexServersBehind are the database servers t's address can lead to, each as a connection of its own.
func (a *App) dexServersBehind(ctx context.Context, t dexTarget) []dexTarget {
	var out []dexTarget
	if t.K8s != nil {
		pods, err := a.dexPods(ctx, t.K8s.ServerID, t.K8s.Namespace)
		if err != nil {
			return nil
		}
		for _, p := range pods {
			if role, _ := dexPodRole(t.Conn.Engine, t.K8s.CRName, p.Metadata.Labels); role != "member" || !p.ready() {
				continue
			}
			if m, err := a.dexPodTarget(ctx, t.Stack, t.K8s.FrameID, p.Metadata.Name); err == nil {
				out = append(out, m)
			}
		}
		return out
	}
	mine, _ := dexAIOInst(t)
	for _, m := range a.dexStackTargets(ctx, t.Stack) {
		inst, _ := dexAIOInst(m)
		if m.Conn.Engine != t.Conn.Engine || m.proxy() != "" || m.K8s != nil || m.Conn.Transport == "exec" || (inst != "") != (mine != "") || mine != "" && m.DialNodeID != t.DialNodeID {
			continue
		}
		out = append(out, m)
	}
	return out
}

// dexNamedServer says whether m is the server at host:port. The name can be the server's own
// (@@hostname, inet_server_addr()) or a proxy's for it. The servers of an All-in-One node share its
// host name and reach each other over loopback, so there the port tells them apart.
func (a *App) dexNamedServer(ctx context.Context, m dexTarget, host, port string) bool {
	if strconv.Itoa(m.Port) != port {
		return false
	}
	if inst, _ := dexAIOInst(m); inst != "" {
		return true
	}
	if net.ParseIP(host) == nil {
		return dexSameHost(m.Conn.Host, host)
	}
	addr, err := a.dexNodeAddr(ctx, m)
	return err == nil && addr == host+":"+port
}

func dexHostPort(server string) (host, port string) {
	i := strings.LastIndexByte(server, ':')
	if i < 0 {
		return server, ""
	}
	return server[:i], server[i+1:]
}

// dexMemberByServer finds the server behind t that calls itself server (dexServerOf's answer).
func (a *App) dexMemberByServer(ctx context.Context, t dexTarget, server string) (dexTarget, bool) {
	host, port := dexHostPort(server)
	if port == "" {
		return dexTarget{}, false
	}
	for _, m := range a.dexServersBehind(ctx, t) {
		if a.dexNamedServer(ctx, m, host, port) {
			return m, true
		}
	}
	return dexTarget{}, false
}

// dexOnServer is what to dial for a second connection to that server: the server itself where a
// proxy or a Service is in between. A Service whose pod cannot be named is dialled again, and the
// caller asks where that ended.
func (a *App) dexOnServer(ctx context.Context, t dexTarget, server string) (dexTarget, bool) {
	if !dexThroughProxy(t) {
		return t, true
	}
	if m, ok := a.dexMemberByServer(ctx, t, server); ok {
		return m, true
	}
	return t, t.service()
}

// dexSameServer says whether two answers of dexServerOf are one server. A PostgreSQL server gives
// the address it was reached at, which inside an All-in-One node is loopback for its proxy.
func dexSameServer(a, b string) bool {
	if a == b {
		return true
	}
	ah, ap := dexHostPort(a)
	bh, bp := dexHostPort(b)
	x, y := net.ParseIP(ah), net.ParseIP(bh)
	return ap == bp && x != nil && y != nil && (x.IsLoopback() || y.IsLoopback())
}

// ---------------------------------------------------------------- All-in-One proxies

// dexAIOProxyTargets are the ports of an All-in-One node's proxies. ProxySQL lets through the
// application's account only (aio_proxy.go); HAProxy passes on any the server knows.
func (a *App) dexAIOProxyTargets(st Stack, n designNode, dep Deployment, domain string) []dexTarget {
	var cfg aioConfig
	_ = json.Unmarshal(dep.Config, &cfg)
	var out []dexTarget
	for _, m := range cfg.Instances {
		if fam := aioFamilyOf(m.Kind); !m.Ready || fam != famProxy && fam != famHAProxy {
			continue
		}
		decl := dexAIODecl(n, m)
		if decl == nil {
			continue
		}
		back, behind, ok := aioProxyBackend(n, cfg, *decl)
		if !ok || !slices.ContainsFunc(behind, func(b aioInstanceRuntime) bool { return b.Ready }) {
			continue
		}
		engine, _, user, pass := aioInstanceCreds(dep, behind[0])
		mk := func(port int, extra, label, kind, note string, preferred bool) {
			role := "proxy"
			if kind == "haproxy-read" {
				role = "replica" // what writes leaves it alone
			}
			out = append(out, dexTarget{
				Stack: st, DialNodeID: n.ID, ContainerID: dep.ContainerID, Port: port, User: user, Pass: pass,
				Conn: dexConnection{
					ID:      dexRef{StackID: st.ID, Shape: dexShapeAIO, Target: n.ID, Extra: m.Inst + "." + extra}.String(),
					StackID: st.ID, StackName: st.Name, NodeID: n.ID, Label: aioTargetLabel(n.Label, m) + " · " + label,
					Engine: engine, Kind: kind, Product: dexProxyNames[dexProxyKind(kind)] + " → " + back.Name, Group: dexGroupFor(engine),
					Role: role, Preferred: preferred, Host: fqdnOf(m.Inst, domain), Port: port, Status: "running", User: user,
					Note: note, Transport: "network", Caps: dexCapsFor(engine, false),
				},
			})
		}
		if m.Kind == "proxysql" {
			var s pxcSecrets
			_ = json.Unmarshal(dep.Secrets, &s)
			if user, pass = s.AppUser, s.AppPassword; user == "" || engine != dexMySQL {
				continue
			}
			mk(m.Ports.Client, "client", "client port", "proxysql", "ProxySQL in front of "+back.Name+", inside an All-in-One node. No rule is set up on it, so every statement goes to the account's own hostgroup, where the writes go", true)
			continue
		}
		mk(m.Ports.Client, "write", "write port", "haproxy-write", "HAProxy in front of "+back.Name+", inside an All-in-One node: its first server, and another one only while that one is down", true)
		mk(m.Ports.Check, "read", "read port", "haproxy-read", "HAProxy in front of "+back.Name+", inside an All-in-One node: every one of its servers in turn, the one that takes writes among them", false)
	}
	return out
}

// dexAIODecl is the instance of the design that a running one belongs to.
func dexAIODecl(n designNode, m aioInstanceRuntime) *aioInstance {
	for i, in := range n.AIOInstances {
		if key := aioSanitizeInst(in.Name); in.Kind == m.Kind && (key == m.Inst || m.Group != "" && key == m.Group) {
			return &n.AIOInstances[i]
		}
	}
	return nil
}

// ---------------------------------------------------------------- ProxySQL's own word

// dexProxySQLAsk runs SQL on the admin interface of the ProxySQL behind t. An operator runs several
// of them, each counting what went through it, so there the rows of all are put together.
func (a *App) dexProxySQLAsk(ctx context.Context, t dexTarget, sql string) ([][]string, error) {
	if t.K8s != nil {
		return a.dexPodProxyAsk(ctx, *t.K8s, sql)
	}
	dep, err := a.store.GetDeployment(t.Conn.StackID, t.DialNodeID)
	if err != nil {
		return nil, err
	}
	p := dexProxy{kind: "proxysql", container: t.ContainerID, port: proxysqlAdminPort}
	if inst, _ := dexAIOInst(t); inst != "" {
		var sec pxcSecrets
		_ = json.Unmarshal(dep.Secrets, &sec)
		m, ok := aioFindInstance(dep, inst)
		if !ok {
			return nil, fmt.Errorf("the instance %s is gone", inst)
		}
		p.port, p.user, p.pass = m.Ports.Admin, sec.ClusterUser, sec.ClusterPassword
	} else {
		var sec proxysqlSecrets
		_ = json.Unmarshal(dep.Secrets, &sec)
		p.user, p.pass = firstNonEmpty(sec.AdminUser, "admin"), firstNonEmpty(sec.AdminPassword, proxysqlAdminPassword())
		if t.Conn.Engine == dexPostgres {
			p.kind, p.port = "proxysql-pg", proxysqlPGAdminPort
		}
	}
	return a.dexProxyAsk(ctx, t.Conn.StackID, p, sql)
}

// dexPodProxyScript takes the password from its first line of input: an argument would show in the
// pod's process list.
const dexPodProxyScript = `IFS= read -r MYSQL_PWD; export MYSQL_PWD; exec mysql --no-defaults -uproxyadmin -h127.0.0.1 -P6032 --protocol=tcp -N -B`

func (a *App) dexPodProxyAsk(ctx context.Context, e k8sEndpoint, sql string) ([][]string, error) {
	pass, ok := a.k8sSecretKey(withEngine(ctx, a.docker), e.ServerID, e.Namespace, e.CRName+"-secrets", "proxyadmin")
	if !ok {
		return nil, fmt.Errorf("the operator's Secret has no account for ProxySQL's admin interface")
	}
	pods, err := a.dexPods(ctx, e.ServerID, e.Namespace)
	if err != nil {
		return nil, err
	}
	var out [][]string
	err = fmt.Errorf("no ProxySQL pod of this cluster is ready")
	seen := map[string]bool{}
	for _, p := range pods {
		l := p.Metadata.Labels
		if l["app.kubernetes.io/instance"] != e.CRName || l["app.kubernetes.io/component"] != "proxysql" || !p.ready() {
			continue
		}
		e.Pod, e.Container = p.Metadata.Name, "proxysql"
		res, xerr := dexK8sExec{eng: a.docker, id: e.ServerID, ep: e}.run(ctx, []string{"sh", "-c", dexPodProxyScript}, nil, []byte(pass+"\n"+sql+"\n"))
		if xerr == nil && res.Code != 0 {
			xerr = fmt.Errorf("the admin interface refused: %s", lastLines(strings.TrimSpace(res.Stderr), 200))
		}
		if xerr != nil {
			if len(out) == 0 {
				err = xerr
			}
			continue
		}
		err = nil
		for _, ln := range strings.Split(strings.TrimRight(res.Stdout, "\n"), "\n") {
			// The digests are each pod's own; the servers and the rules are the same in all.
			if ln == "" || !strings.HasPrefix(ln, "digest\t") && seen[ln] {
				continue
			}
			seen[ln] = true
			cells := strings.Split(ln, "\t")
			for i := range cells {
				cells[i] = strings.NewReplacer(`\t`, "\t", `\n`, "\n", `\\`, `\`).Replace(cells[i])
			}
			out = append(out, cells)
		}
	}
	if len(out) > 0 {
		err = nil
	}
	return out, err
}

// dexProxyWhoFor is the question for one account, in the words of the protocol's own tables.
func dexProxyWhoFor(engine, user string) string {
	q := dexProxyWhoSQL
	if engine == dexPostgres {
		q = strings.NewReplacer("_mysql_", "_pgsql_", "schemaname", "database").Replace(q)
	}
	return strings.Replace(q, "{user}", "'"+strings.ReplaceAll(user, "'", "''")+"'", 1) // the admin interface is SQLite
}

// dexRouteOf asks a session's ProxySQL where it sent the statement that just ended. The servers come
// back as they call themselves, so that they can be compared with what the session was told.
func (a *App) dexRouteOf(ctx context.Context, s *dexSession, stmt string) (dexProxyRoute, bool) {
	rows, err := a.dexProxySQLAsk(ctx, s.Target, dexProxyWhoFor(s.Engine, s.Target.User))
	if err != nil {
		return dexProxyRoute{}, false
	}
	r, ok := dexReadProxyRoute(rows, s.Target.User, s.DB, stmt)
	if !ok {
		return r, false
	}
	behind := a.dexServersBehind(ctx, s.Target)
	r.Servers = slices.Clone(r.Servers)
	for i, x := range r.Servers {
		host, port := dexHostPort(x)
		for _, m := range behind {
			if a.dexNamedServer(ctx, m, host, port) {
				r.Servers[i] = a.dexCallsItself(ctx, m, x)
				break
			}
		}
	}
	return r, true
}

// dexCallsItself is what dexServerOf answers on m, or else when that cannot be told from here.
func (a *App) dexCallsItself(ctx context.Context, m dexTarget, or string) string {
	if m.Conn.Engine == dexPostgres {
		if addr, err := a.dexNodeAddr(ctx, m); err == nil {
			return addr
		}
		return or
	}
	host := m.Conn.Host
	if inst, _ := dexAIOInst(m); inst != "" {
		host = stackHostnames(buildDoc(m.Stack))[m.DialNodeID]
	}
	return host + ":" + strconv.Itoa(m.Port)
}
