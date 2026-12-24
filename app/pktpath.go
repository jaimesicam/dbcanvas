package main

// pktpath.go — proposing the taps of a path (spec 7.2).
//
// The person picks "from this client to this server"; the stack's design says the rest.
// A login through LDAP crosses three hosts and a DNS server, a statement through ProxySQL
// crosses the proxy, a routed MongoDB read crosses the mongos, a config server and a
// shard. Nobody should have to know that before they can capture it, so the proposal reads
// the same fields the provisioners read (LdapDirNodeID, KerberosAuth, OpenBaoNodeID, the
// association lines behind backendFrameForProxySQL, haproxyBackend and pgBouncerBackend,
// FrameID, Role and Shard) and turns them into taps.
//
// Each tap also gets the narrowest BPF filter that still sees the path. Filters are what
// keep a capture of several busy nodes small (spec 11, "Capture size"): a server tap that
// records every client of a production-shaped workload reaches the budget in seconds,
// one that records the chosen client, its directory and DNS does not. The filter is a
// proposal: the browser shows it and the person can widen it before starting.
//
// The proposal is a pure function of the design and the node addresses
// (pktProposePath), so it can be tested on designs written in the test, and the handler
// only adds what needs a running stack: the addresses.

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Path roles: what a tap is for in the path. A node that plays two (the Intranet is
// often the directory and the DNS server) is one tap with its first role and the rest in
// AlsoRoles.
const (
	pktPathClient    = "client"
	pktPathServer    = "server"
	pktPathDirectory = "directory"
	pktPathDNS       = "dns"
	pktPathProxy     = "proxy"
	pktPathMember    = "member"
	pktPathKDC       = "kdc"
	pktPathConfig    = "config"
	pktPathShard     = "shard"
	pktPathVault     = "vault"
)

// pktPathIncludes is what `include=` may name. Members and etcd are only on request: a
// login does not cross them, and on a five-member cluster they would take most of the
// tap budget.
var pktPathIncludes = map[string]string{
	"directory": "the LDAP directory the server authenticates against",
	"kdc":       "the Samba AD DC that issues Kerberos tickets",
	"dns":       "the Intranet, which answers the stack's DNS",
	"vault":     "the OpenBao node holding the server's keyring",
	"proxy":     "a ProxySQL, HAProxy or PgBouncer whose backend is the server",
	"members":   "the other members of the server's cluster",
	"etcd":      "the Patroni members, which each run an etcd member",
	"config":    "a mongos's config servers",
	"shards":    "a mongos's shards, one member each",
}

// pktPathDefaultInclude is what a path includes when the request does not say: the
// dependencies a single operation crosses.
var pktPathDefaultInclude = []string{"directory", "kdc", "dns", "vault", "proxy", "config", "shards"}

// pktPatroniIface is the interface a Patroni member is tapped on, and why.
const (
	pktPatroniIface    = "any"
	pktPatroniIfaceWhy = "listens on every interface (-i any), not only eth0: Patroni reaches the etcd member on its own node over loopback (its keepalives, and the leader txn when it wins the race), which eth0 never carries"
)

// pktPathTap is one proposed tap.
type pktPathTap struct {
	StackID   int64    `json:"stackId"`
	NodeID    string   `json:"nodeId"`
	Label     string   `json:"label"`
	Type      string   `json:"type"`
	Role      string   `json:"role"`
	AlsoRoles []string `json:"alsoRoles,omitempty"`
	Address   string   `json:"address,omitempty"`
	Port      int      `json:"port,omitempty"`   // the port this node serves the path on, 0 for a client
	Engine    string   `json:"engine,omitempty"` // the database protocol it serves the path with, "" for a client or a directory
	// Filter is the BPF expression for the tap. It is meant for pktTapSpec.PathFilter,
	// which replaces the node's port terms instead of being ANDed with them.
	Filter string `json:"filter"`
	// Iface is the interface to listen on, "" for the node's stack interface. A Patroni
	// member gets "any": Patroni talks to the etcd member on its own node over loopback,
	// which a capture of eth0 never sees (the PostgreSQL lab of 2026-12-19, s5: the
	// winning leader txn of the member with the local etcd was on no capture at all).
	Iface   string `json:"iface,omitempty"`
	Why     string `json:"why"`
	Running bool   `json:"running"`
}

// pktPathPlan is the answer of GET /api/pktinspect/paths.
type pktPathPlan struct {
	StackID int64        `json:"stackId"`
	From    string       `json:"from"`
	To      string       `json:"to"`
	Include []string     `json:"include"`
	Taps    []pktPathTap `json:"taps"`
	// Left are taps the design suggests that did not fit under pktMaxTaps, in the order
	// they would have been added.
	Left  []pktPathTap `json:"left,omitempty"`
	Hosts []pktHost    `json:"hosts"`
	Notes []string     `json:"notes,omitempty"`
}

// pktServicePort is the port a node of this type serves its clients on, and the
// protocol name used in a "why".
func pktServicePort(typ string) int {
	switch typ {
	case "proxysql":
		return proxysqlMySQLPort
	case "haproxy":
		return haproxyWritePort
	case "pgbouncer":
		return pgBouncerPort
	case "openbao":
		return openbaoAPIPort
	case "valkey", "valkeycluster":
		return valkeyClientPort
	}
	switch engineForType(typ) {
	case pktEngineMySQL:
		return 3306
	case pktEnginePostgres:
		return 5432
	case pktEngineMongoDB:
		return mongoClientPort
	}
	return 0
}

// pktClusterPorts is what members of a cluster of this type talk to each other on,
// besides the client port.
func pktClusterPorts(typ string) []int {
	switch typ {
	case "pxc", "mariadbgalera":
		return []int{4444, 4567, 4568}
	case "patroni":
		return []int{2379, 2380, 8008}
	case "valkeycluster":
		return []int{16379, 26379}
	case "innodb", "mysqlceinnodb":
		return []int{33061}
	}
	return nil
}

func pktIsProxyType(typ string) bool {
	return typ == "proxysql" || typ == "haproxy" || typ == "pgbouncer"
}

// pktPortsBPF is "port 1" or "(port 1 or port 2)".
func pktPortsBPF(ports ...int) string {
	seen := map[int]bool{}
	var ps []int
	for _, p := range ports {
		if p > 0 && !seen[p] {
			seen[p] = true
			ps = append(ps, p)
		}
	}
	sort.Ints(ps)
	terms := make([]string, len(ps))
	for i, p := range ps {
		terms[i] = "port " + strconv.Itoa(p)
	}
	if len(terms) == 1 {
		return terms[0]
	}
	return "(" + strings.Join(terms, " or ") + ")"
}

// pktHostsBPF is "host a" or "(host a or host b)"; addresses not known are left out.
func pktHostsBPF(addrs ...string) string {
	var terms []string
	seen := map[string]bool{}
	for _, a := range addrs {
		if a != "" && !seen[a] {
			seen[a] = true
			terms = append(terms, "host "+a)
		}
	}
	if len(terms) == 1 {
		return terms[0]
	}
	if len(terms) == 0 {
		return ""
	}
	return "(" + strings.Join(terms, " or ") + ")"
}

// pktOrBPF joins non-empty alternatives with "or", parenthesising each compound one.
func pktOrBPF(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if strings.Contains(p, " and ") && !pktOneGroup(p) {
			p = "(" + p + ")"
		}
		out = append(out, p)
	}
	return strings.Join(out, " or ")
}

// pktOneGroup reports whether the expression is one parenthesised group: "(a) and (b)"
// starts and ends with a parenthesis but is not one.
func pktOneGroup(p string) bool {
	if !strings.HasPrefix(p, "(") || !strings.HasSuffix(p, ")") {
		return false
	}
	depth := 0
	for i, r := range p {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(p)-1 {
				return false
			}
		}
	}
	return true
}

// pktHostPorts is "host H and port P"; with no address, only the port.
func pktHostPorts(addr string, ports ...int) string {
	pp := pktPortsBPF(ports...)
	if h := pktHostsBPF(addr); h != "" {
		return h + " and " + pp
	}
	return pp
}

// pktAuthOf is the directory and Kerberos settings that apply to a server node: its
// frame's for a cluster member (clusterauth.go, mongoclusterauth.go), its own otherwise.
func pktAuthOf(doc designDoc, n designNode) (ldap bool, dirID string, kerberos bool, vault bool, baoID string) {
	if n.FrameID != "" {
		for _, f := range doc.Frames {
			if f.ID == n.FrameID && (f.LdapAuth || f.KerberosAuth || f.EnableVault) {
				return f.LdapAuth, f.LdapDirNodeID, f.KerberosAuth, f.EnableVault, f.OpenBaoNodeID
			}
		}
	}
	return n.LdapAuth, n.LdapDirNodeID, n.KerberosAuth, n.EnableVault, n.OpenBaoNodeID
}

// pktProxiesFor is every proxy node whose backend is the server: the frame it belongs
// to, or the node itself for a standalone PostgreSQL behind PgBouncer.
func pktProxiesFor(doc designDoc, server designNode) []designNode {
	var out []designNode
	for _, n := range doc.Nodes {
		switch n.Type {
		case "proxysql":
			f, _, ok := backendFrameForProxySQL(doc, n.ID)
			if !ok && n.FrameID != "" {
				f, _, ok = backendFrameForProxySQL(doc, n.FrameID)
			}
			if ok && server.FrameID != "" && f.ID == server.FrameID {
				out = append(out, n)
			}
		case "haproxy":
			if f, _, ok := haproxyBackend(doc, n.ID); ok && server.FrameID != "" && f.ID == server.FrameID {
				out = append(out, n)
			}
		case "pgbouncer":
			if _, f, bn, ok := pgBouncerBackend(doc, n.ID); ok &&
				((server.FrameID != "" && f.ID == server.FrameID) || (bn.ID != "" && bn.ID == server.ID)) {
				out = append(out, n)
			}
		}
	}
	return out
}

// pktProxyBackends is the data members behind a proxy, for a path whose "to" is the
// proxy itself.
func pktProxyBackends(doc designDoc, proxy designNode) []designNode {
	frameID, nodeID := "", ""
	switch proxy.Type {
	case "proxysql":
		f, _, ok := backendFrameForProxySQL(doc, proxy.ID)
		if !ok && proxy.FrameID != "" {
			f, _, ok = backendFrameForProxySQL(doc, proxy.FrameID)
		}
		if ok {
			frameID = f.ID
		} else if _, f, bn, ok := proxysqlPGBackend(doc, proxy.ID); ok {
			frameID, nodeID = f.ID, bn.ID
		}
	case "haproxy":
		if f, _, ok := haproxyBackend(doc, proxy.ID); ok {
			frameID = f.ID
		}
	case "pgbouncer":
		if _, f, bn, ok := pgBouncerBackend(doc, proxy.ID); ok {
			frameID, nodeID = f.ID, bn.ID
		}
	}
	var out []designNode
	for _, n := range doc.Nodes {
		if (nodeID != "" && n.ID == nodeID) || (frameID != "" && n.FrameID == frameID && pktServicePort(n.Type) > 0 &&
			n.Role != "arbitrator") {
			out = append(out, n)
		}
	}
	return out
}

// pktProposePath works out the taps of a path from the design. addr maps a node id to
// its stack address ("" or missing for a node that is not running).
func pktProposePath(stackID int64, doc designDoc, from, to string, include []string, addr map[string]string) (pktPathPlan, error) {
	plan := pktPathPlan{StackID: stackID, From: from, To: to}
	nodes := map[string]designNode{}
	for _, n := range doc.Nodes {
		nodes[n.ID] = n
	}
	// No client node: DBCanvas itself asks (a Database Explorer session), and has no tap.
	client, ok := nodes[from]
	if !ok && from != "" {
		return plan, fmt.Errorf("the stack has no node %q", from)
	}
	target, ok := nodes[to]
	if !ok {
		return plan, fmt.Errorf("the stack has no node %q", to)
	}
	if from == to {
		return plan, fmt.Errorf("a path needs two different nodes")
	}
	if target.Type == "aio" || client.Type == "aio" {
		return plan, fmt.Errorf("paths through an All-in-One node are not proposed yet: tap its node directly")
	}
	if pktServicePort(target.Type) == 0 {
		return plan, fmt.Errorf("%s is a %s node, which serves no database protocol a path can end at", target.Label, target.Type)
	}
	inc := map[string]bool{}
	if len(include) == 0 {
		include = pktPathDefaultInclude
	}
	for _, s := range include {
		s = pktLowerTrim(s)
		if s == "" {
			continue
		}
		if _, ok := pktPathIncludes[s]; !ok {
			return plan, fmt.Errorf("include: %q is not one of %s", s, strings.Join(pktSortedKeys(pktPathIncludes), ", "))
		}
		inc[s] = true
	}
	plan.Include = pktSortedKeys(inc)

	// The endpoint the client connects to, and the server(s) behind it.
	front := target
	servers := []designNode{target}
	var proxies []designNode
	if pktIsProxyType(target.Type) {
		servers = pktProxyBackends(doc, target)
		if len(servers) == 0 {
			plan.Notes = append(plan.Notes, target.Label+" has no backend drawn on the canvas: only the client and the proxy are tapped")
		}
		proxies = []designNode{target}
	} else if inc["proxy"] {
		proxies = pktProxiesFor(doc, target)
		if len(proxies) > 0 {
			front = proxies[0]
			if len(proxies) > 1 {
				var labels []string
				for _, p := range proxies[1:] {
					labels = append(labels, p.Label)
				}
				plan.Notes = append(plan.Notes, fmt.Sprintf("%s also has %s in front of it; the path goes through %s",
					target.Label, strings.Join(labels, ", "), front.Label))
				proxies = proxies[:1]
			}
		}
	}
	frontPort := pktServicePort(front.Type)
	if front.Type == "proxysql" && len(servers) > 0 && engineForType(servers[0].Type) == "postgres" {
		frontPort = proxysqlPGPort
	}
	serverAddrs := func() []string {
		var out []string
		for _, s := range servers {
			out = append(out, addr[s.ID])
		}
		return out
	}

	type dep struct {
		n    designNode
		role string
		why  string
	}
	var deps []dep
	add := func(n designNode, role, why string) { deps = append(deps, dep{n, role, why}) }

	// What the server depends on, read from the first server (a proxy's backends share
	// their frame's settings).
	var dirNode, kdcNode, dnsNode, baoNode *designNode
	if len(servers) > 0 {
		s := servers[0]
		ldap, dirID, kerberos, vault, baoID := pktAuthOf(doc, s)
		if (ldap || kerberos) && dirID != "" {
			if d, ok := nodes[dirID]; ok && inc["directory"] {
				dirNode = &d
			}
		}
		if kerberos && inc["kdc"] {
			if d, ok := nodes[dirID]; ok && d.Type == "sambaad" {
				kdcNode = &d
			} else {
				for _, n := range doc.Nodes {
					if n.Type == "sambaad" {
						n := n
						kdcNode = &n
						break
					}
				}
			}
		}
		if vault && baoID != "" && inc["vault"] {
			if d, ok := nodes[baoID]; ok {
				baoNode = &d
			}
		}
	}
	if inc["dns"] {
		for _, n := range doc.Nodes {
			if n.Type == "intranet" {
				n := n
				dnsNode = &n
				break
			}
		}
	}

	// The taps, in the order they matter.
	if client.ID != "" {
		add(client, pktPathClient, fmt.Sprintf("where the operation starts: its connection to %s on port %d and its DNS lookups", front.Label, frontPort))
	}
	for _, p := range proxies {
		add(p, pktPathProxy, fmt.Sprintf("sits between the client and %s: which backend got the statement and the time it added", pktLabels(servers)))
	}
	for _, s := range servers {
		why := "the server: what it received, and what it asked of others while the client waited"
		if len(proxies) > 0 {
			why = fmt.Sprintf("a backend of %s: the statement as the proxy sent it on", proxies[0].Label)
		}
		add(s, pktPathServer, why)
	}
	if dirNode != nil {
		add(*dirNode, pktPathDirectory, fmt.Sprintf("%s authenticates against it: the binds and searches of each login", target.Label))
	}
	if kdcNode != nil {
		add(*kdcNode, pktPathKDC, "issues the Kerberos tickets: the AS and TGS exchanges, clock skew and unknown principals")
	}
	if dnsNode != nil {
		add(*dnsNode, pktPathDNS, "answers the stack's DNS: the client's lookup of the server and the server's of its peers")
	}
	if baoNode != nil {
		add(*baoNode, pktPathVault, "holds the server's keyring")
	}

	// Cluster neighbours.
	var config, shards, members []designNode
	for _, s := range servers[:min(1, len(servers))] {
		if s.Type == "psmdb" && s.Role == "mongos" && s.FrameID != "" {
			seenShard := map[int]bool{}
			for _, n := range doc.Nodes {
				if n.FrameID != s.FrameID || n.ID == s.ID {
					continue
				}
				switch n.Role {
				case "config":
					if inc["config"] {
						config = append(config, n)
					}
				case "shard":
					if inc["shards"] && !seenShard[n.Shard] {
						seenShard[n.Shard] = true
						shards = append(shards, n)
					}
				}
			}
		}
		if s.FrameID != "" && (inc["members"] || (inc["etcd"] && s.Type == "patroni")) {
			for _, n := range doc.Nodes {
				if n.FrameID != s.FrameID || n.ID == s.ID || pktServicePort(n.Type) == 0 && n.Role != "arbitrator" {
					continue
				}
				already := false
				for _, o := range servers {
					already = already || o.ID == n.ID
				}
				// In a sharded cluster "members" are the server's own replica set.
				if s.Type == "psmdb" && (n.Role != s.Role || n.Shard != s.Shard) {
					continue
				}
				if !already {
					members = append(members, n)
				}
			}
		}
	}
	sort.Slice(shards, func(i, j int) bool { return shards[i].Shard < shards[j].Shard })
	for _, n := range config {
		add(n, pktPathConfig, "a config server: the mongos reads the routing table from it, and refreshes it after StaleConfig")
	}
	for _, n := range shards {
		add(n, pktPathShard, fmt.Sprintf("a member of shard %d: routed commands arrive here with their shard version (the design does not say which member is primary)", n.Shard))
	}
	for _, n := range members {
		why := "a member of the same cluster: replication and cluster traffic"
		if s := servers[0]; s.Type == "patroni" {
			why = "a Patroni member and an etcd member: the leader key and the REST health checks"
		} else if s.Type == "pxc" || s.Type == "mariadbgalera" {
			why = "a Galera member: the write-set, its certification and flow control"
		} else if s.Type == "valkeycluster" && frameByID(doc, s.FrameID).ValkeyMode == "sentinel" {
			why = "a member of the same Valkey with Sentinel: replication, and its Sentinel, which votes on a failover"
		} else if s.Type == "valkeycluster" {
			why = "a member of the Valkey cluster: the gossip bus and the nodes MOVED or ASK names"
		}
		add(n, pktPathMember, why)
	}

	// One tap per node: a node with two roles keeps the first and lists the other.
	byNode := map[string]int{}
	var taps []pktPathTap
	for _, d := range deps {
		if i, ok := byNode[d.n.ID]; ok {
			taps[i].AlsoRoles = append(taps[i].AlsoRoles, d.role)
			taps[i].Why += "; also " + d.why
			continue
		}
		byNode[d.n.ID] = len(taps)
		port := 0
		if d.role != pktPathClient {
			port = pktServicePort(d.n.Type)
			if d.n.ID == front.ID {
				port = frontPort
			}
			if d.role == pktPathDirectory {
				port = 389
			} else if d.role == pktPathKDC {
				port = 88
			} else if d.role == pktPathDNS {
				port = 53
			}
		}
		engine := ""
		switch d.role {
		case pktPathServer, pktPathProxy, pktPathMember, pktPathConfig, pktPathShard:
			engine = pktActionEngineOf(doc, d.n)
		}
		taps = append(taps, pktPathTap{StackID: stackID, NodeID: d.n.ID, Label: d.n.Label, Type: d.n.Type,
			Role: d.role, Port: port, Engine: engine, Why: d.why, Address: addr[d.n.ID], Running: addr[d.n.ID] != ""})
	}
	// Patroni members: every interface, for the node-local etcd conversation.
	for i := range taps {
		if taps[i].Type == "patroni" {
			taps[i].Iface = pktPatroniIface
			taps[i].Why += "; " + pktPatroniIfaceWhy
		}
	}

	// Filters, now that every node's roles are known.
	a := func(n *designNode) string {
		if n == nil {
			return ""
		}
		return addr[n.ID]
	}
	clientAddr, frontAddr := addr[client.ID], addr[front.ID]
	srvPort := 0
	if len(servers) > 0 {
		srvPort = pktServicePort(servers[0].Type)
	}
	var memberAddrs []string
	for _, n := range append(append(append([]designNode{}, members...), config...), shards...) {
		memberAddrs = append(memberAddrs, addr[n.ID])
	}
	kerb := func() string {
		if kdcNode == nil {
			return ""
		}
		return pktHostPorts(a(kdcNode), 88, 464)
	}
	dns := "port 53"
	for i := range taps {
		t := &taps[i]
		var f string
		switch t.Role {
		case pktPathClient:
			f = pktOrBPF(pktHostPorts(frontAddr, frontPort), kerb(), dns)
		case pktPathProxy:
			f = pktOrBPF(pktHostPorts(clientAddr, frontPort), pktHostPorts(pktFirst(serverAddrs()...), srvPort), dns)
			if len(servers) > 1 {
				f = pktOrBPF(pktHostPorts(clientAddr, frontPort), pktHostsBPF(serverAddrs()...)+" and "+pktPortsBPF(srvPort), dns)
			}
		case pktPathServer:
			from := clientAddr
			if len(proxies) > 0 {
				from = frontAddr
			}
			parts := []string{pktHostPorts(from, srvPort)}
			if dirNode != nil {
				parts = append(parts, pktHostPorts(a(dirNode), 389, 636))
			}
			parts = append(parts, kerb())
			if baoNode != nil {
				parts = append(parts, pktHostPorts(a(baoNode), openbaoAPIPort))
			}
			if h := pktHostsBPF(memberAddrs...); h != "" {
				n := nodes[t.NodeID]
				parts = append(parts, h+" and "+pktPortsBPF(append([]int{srvPort}, pktClusterPorts(n.Type)...)...))
			}
			parts = append(parts, dns)
			f = pktOrBPF(parts...)
		case pktPathDirectory, pktPathKDC, pktPathDNS, pktPathVault:
			roles := append([]string{t.Role}, t.AlsoRoles...)
			var parts []string
			for _, r := range roles {
				switch r {
				case pktPathDirectory:
					parts = append(parts, pktHostsBPF(serverAddrs()...)+" and "+pktPortsBPF(389, 636))
				case pktPathKDC:
					parts = append(parts, pktHostsBPF(append(serverAddrs(), clientAddr)...)+" and "+pktPortsBPF(88, 464))
				case pktPathVault:
					parts = append(parts, pktHostsBPF(serverAddrs()...)+" and "+pktPortsBPF(openbaoAPIPort))
				}
			}
			parts = append(parts, dns)
			for i, p := range parts {
				parts[i] = strings.TrimPrefix(p, " and ")
			}
			f = pktOrBPF(parts...)
		case pktPathConfig, pktPathShard:
			f = pktHostPorts(pktFirst(serverAddrs()...), mongoClientPort)
		case pktPathMember:
			n := nodes[t.NodeID]
			f = pktHostsBPF(serverAddrs()...) + " and " + pktPortsBPF(append([]int{pktServicePort(n.Type)}, pktClusterPorts(n.Type)...)...)
			f = strings.TrimPrefix(f, " and ")
		}
		t.Filter = f
		if !t.Running {
			plan.Notes = append(plan.Notes, t.Label+" is not running: it cannot be tapped, and its address is missing from the other filters")
		}
	}
	if len(taps) > pktMaxTaps {
		plan.Left = taps[pktMaxTaps:]
		taps = taps[:pktMaxTaps]
		plan.Notes = append(plan.Notes, fmt.Sprintf("the design suggests %d taps; a capture has at most %d, so %s are left out",
			len(taps)+len(plan.Left), pktMaxTaps, pktTapLabels(plan.Left)))
	}
	plan.Taps = taps
	return plan, nil
}

func pktFirst(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func pktLabels(ns []designNode) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Label)
	}
	return strings.Join(out, ", ")
}

func pktTapLabels(ts []pktPathTap) string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Label)
	}
	return strings.Join(out, ", ")
}

func pktSortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// handlePktPaths answers GET /api/pktinspect/paths?stackId&from&to[&include=a,b].
func (a *App) handlePktPaths(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	q := r.URL.Query()
	stackID, _ := strconv.ParseInt(q.Get("stackId"), 10, 64)
	st, err := a.store.GetStack(stackID)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("stack %d not found", stackID))
		return
	}
	var include []string
	if s := q.Get("include"); s != "" {
		include = strings.Split(s, ",")
	}
	if q.Get("from") == "" {
		writeErr(w, http.StatusBadRequest, "name the client node of the path in from")
		return
	}
	hosts := a.pktStackHosts(r.Context(), []int64{stackID})
	addr := map[string]string{}
	var list []pktHost
	for ip, h := range hosts {
		addr[h.NodeID] = ip
		list = append(list, h)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	plan, err := pktProposePath(stackID, buildDoc(st), q.Get("from"), q.Get("to"), include, addr)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	plan.Hosts = list
	if plan.Hosts == nil {
		plan.Hosts = []pktHost{}
	}
	writeJSON(w, http.StatusOK, plan)
}

// pktValidatePathFilter checks a computed path filter: the characters of
// pktValidateFilter, with room for the several host and port terms a path needs.
func pktValidatePathFilter(f string) error {
	if !pktFilterOK.MatchString(f) {
		return fmt.Errorf("path filter contains characters that are not valid in a BPF expression")
	}
	if len(f) > 1000 {
		return fmt.Errorf("path filter is too long")
	}
	return nil
}

// pktTapFilter is how a tap's request filter is built from a spec: a path filter
// replaces the node's port terms (NoFilter, so pktBPF uses it as it is) and the
// person's own filter is ANDed onto it; without one, today's behaviour.
func pktTapFilter(sp pktTapSpec) (filter string, noFilter bool) {
	pf := strings.TrimSpace(sp.PathFilter)
	if pf == "" || sp.AllPorts {
		return sp.Filter, sp.AllPorts
	}
	if f := strings.TrimSpace(sp.Filter); f != "" {
		return "(" + pf + ") and (" + f + ")", true
	}
	return pf, true
}
