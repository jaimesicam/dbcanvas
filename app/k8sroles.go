package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k8sroles.go: what each database pod is to its cluster, and which one receives the writes.
//
// At no cost: the labels the operators keep, the custom resource's status and the EndpointSlices
// are already in the moment. When somebody asked for database readings (k8sdbread.go) a fresh one
// wins, since it is the member's own word. A capture adds the files the collector saved.
//
// A writer is a pod that takes writes now: the primary by name is not one while the Service in
// front of it has no ready endpoint. That gap is what a failover costs.

// k8sDBFresh is how old a database reading may be and still speak for its member.
const k8sDBFresh = 90 * time.Second

// k8sDBPod is a pod that belongs to a database cluster.
type k8sDBPod struct {
	it      *k3dRawItem
	kind    string // pxc | mysql | mongo | pg, and for a pod in front of them: proxy | mongos | config
	proxy   string // haproxy | proxysql | router | pgbouncer
	cluster string // the cluster's name
	set     string
	ready   bool
	ordinal int
}

const (
	pgoLabel  = "postgres-operator.crunchydata.com/"
	instLabel = "app.kubernetes.io/instance"
	compLabel = "app.kubernetes.io/component"
)

// k8sDBPodOf reads a pod's labels, each operator's own. ok is false for a pod that is no part of a
// database cluster (an operator, a backup job, anything else).
func k8sDBPodOf(it *k3dRawItem) (k8sDBPod, bool) {
	l := it.Metadata.Labels
	p := k8sDBPod{it: it, cluster: l[instLabel], ordinal: k8sOrdinal(it.Metadata.Name)}
	switch {
	case l["cnpg.io/cluster"] != "":
		p.cluster = l["cnpg.io/cluster"]
		switch {
		case l["cnpg.io/podRole"] == "pooler" || l["cnpg.io/poolerName"] != "":
			p.kind, p.proxy = "proxy", "pgbouncer"
		case l["cnpg.io/podRole"] == "instance" || l["cnpg.io/instanceName"] != "":
			p.kind = "pg"
		}
	case l[pgoLabel+"cluster"] != "":
		p.cluster = l[pgoLabel+"cluster"]
		switch {
		case l[pgoLabel+"role"] == "pgbouncer":
			p.kind, p.proxy = "proxy", "pgbouncer"
		case l[pgoLabel+"data"] == "postgres" && l[pgoLabel+"instance"] != "":
			p.kind = "pg"
		}
	case p.cluster != "":
		switch comp := l[compLabel]; comp {
		case "pxc":
			p.kind = "pxc"
		case "mysql", "database":
			if strings.Contains(l["app.kubernetes.io/name"], "mysql") || l["mysql.percona.com/primary"] != "" {
				p.kind = "mysql"
			}
		case "haproxy", "proxysql", "router":
			p.kind, p.proxy = "proxy", comp
		case "proxy": // Percona Server's operator from 1.0 on: the name label says which
			switch n := l["app.kubernetes.io/name"]; n {
			case "haproxy", "proxysql", "router":
				p.kind, p.proxy = "proxy", n
			}
		case "mongod", "nonVoting", "hidden", "arbiter":
			p.kind, p.set = "mongo", l["app.kubernetes.io/replset"]
		case "mongos":
			p.kind = "mongos"
		case "cfg":
			p.kind, p.set = "config", l["app.kubernetes.io/replset"]
		}
	}
	if p.kind == "" {
		return p, false
	}
	p.ready = k8sPodReady(it)
	return p, true
}

// k8sOrdinal is the number a StatefulSet (or CloudNativePG) puts at the end of a pod's name, -1
// for none.
func k8sOrdinal(name string) int {
	i := strings.LastIndexByte(name, '-')
	if i < 0 {
		return -1
	}
	n, err := strconv.Atoi(name[i+1:])
	if err != nil {
		return -1
	}
	return n
}

func k8sPodStatusOf(it *k3dRawItem) k3dPodStatus {
	return k8sRemember(it, "podstatus", func() (st k3dPodStatus) {
		json.Unmarshal(it.Status, &st)
		return st
	})
}

// k8sDisruption is why a pod is being moved away: EvictionByEvictionAPI (a drain),
// DeletionByTaintManager (its node is lost), PreemptionByScheduler. "" when it is not.
func k8sDisruption(it *k3dRawItem) string {
	for _, c := range k8sPodStatusOf(it).Conditions {
		if c.Type == "DisruptionTarget" && c.Status == "True" {
			return c.Reason
		}
	}
	return ""
}

// k8sPodReady says whether a pod serves: Ready, and not on its way out.
func k8sPodReady(it *k3dRawItem) bool {
	if it == nil || it.Metadata.DeletionTimestamp != "" {
		return false
	}
	for _, c := range k8sPodStatusOf(it).Conditions {
		if c.Type == "Ready" {
			return c.Status == "True"
		}
	}
	return false
}

// k8sCRNames are the custom resource kinds a cluster of each engine is, most telling first.
var k8sCRNames = map[string][]string{
	"pxc":   {"PerconaXtraDBCluster"},
	"mysql": {"PerconaServerMySQL"},
	"mongo": {"PerconaServerMongoDB"},
	"pg":    {"Cluster", "PerconaPGCluster", "PostgresCluster"},
}

// k8sDBCluster is one database cluster of a moment.
type k8sDBCluster struct {
	name, ns, engine string
	cr               *k3dRawItem // nil when it is not in the moment
	uid              string
	pods             []k8sDBPod
}

// dbClusters groups the database pods by cluster, in a stable order.
func (m *k8sMoment) dbClusters() []*k8sDBCluster {
	by, out := map[string]*k8sDBCluster{}, []*k8sDBCluster(nil)
	for _, it := range m.ofKind("Pod") {
		p, ok := k8sDBPodOf(it)
		if !ok {
			continue
		}
		key := it.Metadata.Namespace + "/" + p.cluster
		c := by[key]
		if c == nil {
			c = &k8sDBCluster{name: p.cluster, ns: it.Metadata.Namespace}
			by[key] = c
			out = append(out, c)
		}
		c.pods = append(c.pods, p)
		switch p.kind {
		case "pxc", "mysql", "mongo", "pg":
			c.engine = p.kind
		case "mongos", "config":
			c.engine = "mongo"
		}
	}
	kept := out[:0]
	for _, c := range out {
		if c.engine == "" {
			continue // proxies alone, or somebody else's chart with the same labels
		}
		for _, k := range k8sCRNames[c.engine] {
			if c.cr = m.find(k, c.ns, c.name); c.cr != nil {
				break
			}
		}
		if c.cr != nil {
			c.uid = k8sUID(c.cr)
		} else {
			c.uid = k8sUID(m.rootOwner(c.pods[0].it))
		}
		sort.Slice(c.pods, func(i, j int) bool { return c.pods[i].it.Metadata.Name < c.pods[j].it.Metadata.Name })
		kept = append(kept, c)
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].uid < kept[j].uid })
	return kept
}

// rootOwner is the object at the top of the chain of owners that is in the moment, or it itself.
func (m *k8sMoment) rootOwner(it *k3dRawItem) *k3dRawItem {
	for range 8 {
		var up *k3dRawItem
		for _, r := range it.Metadata.OwnerReferences {
			if up == nil || r.Controller {
				o := m.item(r.UID)
				if o == nil { // a newer collector's capture has no uid on the objects
					if o = m.find(r.Kind, it.Metadata.Namespace, r.Name); o == nil {
						o = m.find(r.Kind, "", r.Name)
					}
					if o != nil && o.Metadata.UID != "" { // made again under the same name
						o = nil
					}
				}
				if o != nil {
					up = o
				}
			}
		}
		if up == nil {
			return it
		}
		it = up
	}
	return it
}

// slicePods are the pods behind a Service: every one its EndpointSlices name, and which are ready.
// known is false when the moment holds no slice of it, or one whose addresses are nobody's we know.
func (m *k8sMoment) slicePods(ns, svc string) (ready map[string]bool, known bool) {
	ready = map[string]bool{}
	if svc == "" {
		return ready, false
	}
	var ips map[string]string
	strange := false
	for _, it := range m.ofKind("EndpointSlice") {
		if it.Metadata.Namespace != ns || it.Metadata.Labels["kubernetes.io/service-name"] != svc {
			continue
		}
		known = true
		for _, e := range k8sSliceEndpoints(it) {
			if e.Pod == "" {
				if ips == nil {
					ips = map[string]string{}
					for _, p := range m.ofKind("Pod") {
						if ip := k8sPodStatusOf(p).PodIP; ip != "" && p.Metadata.Namespace == ns {
							ips[ip] = p.Metadata.Name
						}
					}
				}
				e.Pod = ips[e.IP]
			}
			if e.Pod == "" {
				strange = true
				continue
			}
			ready[e.Pod] = ready[e.Pod] || e.Ready && !e.Term
		}
	}
	return ready, known && (len(ready) > 0 || !strange)
}

// writeService names the Service of a cluster that only the primary answers on, "" for none.
func (m *k8sMoment) writeService(c *k8sDBCluster) string {
	var names []string
	switch c.engine {
	case "pg":
		names = []string{c.name + "-rw", c.name + "-ha", c.name + "-primary"}
	case "mysql":
		names = []string{c.name + "-mysql-primary", c.name + "-primary"}
	}
	for _, n := range names {
		if ready, known := m.slicePods(c.ns, n); known {
			for _, p := range c.pods {
				if _, in := ready[p.it.Metadata.Name]; in {
					return n
				}
			}
			// A Service nobody answers on is the moment writes have nowhere to go, but only
			// where it is the primary's own: Crunchy's -primary is headless and never lists one.
			if n == c.name+"-rw" || n == c.name+"-mysql-primary" || n == c.name+"-ha" {
				return n
			}
		}
	}
	return ""
}

// k8sRolesOf is the role line of every database pod, by pod uid.
func k8sRolesOf(m *k8sMoment) map[string]k8sRole {
	if m == nil {
		return nil
	}
	if m.roles != nil {
		return m.roles
	}
	out := map[string]k8sRole{}
	for _, c := range m.dbClusters() {
		m.clusterRoles(c, out)
	}
	m.roles = out
	return out
}

func (m *k8sMoment) clusterRoles(c *k8sDBCluster, out map[string]k8sRole) {
	ready, size := 0, 0
	for _, p := range c.pods {
		if p.kind == c.engine {
			size++
			if p.ready {
				ready++
			}
		}
	}
	var st struct {
		PXC struct{ Size, Ready int } `json:"pxc"`
		// CloudNativePG
		CurrentPrimary string `json:"currentPrimary"`
		Instances      int    `json:"instances"`
		Replsets       map[string]struct {
			Size, Ready int
			Members     map[string]struct {
				StateStr string `json:"stateStr"`
			} `json:"members"`
		} `json:"replsets"`
		MySQL struct{ Size, Ready int } `json:"mysql"`
	}
	if c.cr != nil {
		json.Unmarshal(c.cr.Status, &st)
	}
	want := max(size, st.PXC.Size, st.MySQL.Size, st.Instances)
	count := fmt.Sprintf("%d of %d ready", ready, want)

	roles := map[string]*k8sRole{} // by pod name
	put := func(p k8sDBPod, role, text, source string) *k8sRole {
		r := &k8sRole{Role: role, Text: text, Source: source, Pod: p.it.Metadata.Name, Cluster: c.uid, Set: p.set, Size: want}
		roles[p.it.Metadata.Name] = r
		return r
	}
	switch c.engine {
	case "pxc":
		for _, p := range c.pods {
			if p.kind == "pxc" {
				put(p, "member", "Member · "+count, "pod status")
			}
		}
	case "mysql":
		for _, p := range c.pods {
			if p.kind != "mysql" {
				continue
			}
			role := "replica"
			if p.it.Metadata.Labels["mysql.percona.com/primary"] == "true" {
				role = "primary"
			}
			put(p, role, k8sUpper(role)+" · "+count, "label mysql.percona.com/primary")
		}
	case "pg":
		for _, p := range c.pods {
			if p.kind != "pg" {
				continue
			}
			l := p.it.Metadata.Labels
			v, src := l["cnpg.io/instanceRole"], "label cnpg.io/instanceRole"
			if v == "" {
				v, src = l[pgoLabel+"role"], "label "+pgoLabel+"role"
			}
			if v == "" {
				v, src = l["role"], "label role"
			}
			role := map[string]string{"primary": "primary", "master": "primary", "replica": "replica"}[v]
			if role == "" && st.CurrentPrimary != "" {
				role, src = "replica", "Cluster status, currentPrimary"
				if st.CurrentPrimary == p.it.Metadata.Name {
					role = "primary"
				}
			}
			if role == "" {
				put(p, "member", "Member · "+count, "pod status")
				continue
			}
			put(p, role, k8sUpper(role)+" · "+count, src)
		}
	case "mongo":
		sets := map[string]bool{}
		for _, p := range c.pods {
			if p.kind == "mongo" {
				sets[p.set] = true
			}
		}
		for _, p := range c.pods {
			if p.kind != "mongo" && p.kind != "config" {
				continue
			}
			rs := st.Replsets[p.set]
			state := rs.Members[p.it.Metadata.Name].StateStr
			role, n := strings.ToLower(state), max(rs.Size, len(rs.Members))
			switch {
			case strings.HasPrefix(state, "("): // "(not reachable/healthy)"
				role = "unreachable"
			case role == "startup" || role == "startup2" || role == "recovering":
				role = "starting"
			case p.it.Metadata.Labels[compLabel] == "arbiter":
				role = "arbiter"
			case role == "":
				role = "member"
			}
			text := k8sUpper(role)
			if p.kind == "config" {
				text = "Config server, " + role
			} else if len(sets) > 1 && p.set != "" {
				text += " of " + p.set
			}
			if n > 0 {
				text += fmt.Sprintf(" · %d of %d ready", rs.Ready, rs.Size)
			}
			r := put(p, role, text, "PerconaServerMongoDB status, replsets."+p.set+".members")
			if state == "" {
				r.Source = "pod status"
			}
			if n > 0 {
				r.Size = n
			}
			if len(sets) <= 1 && p.kind == "mongo" {
				r.Set = ""
			}
			if p.kind == "config" {
				r.Set = "config servers"
			}
		}
	}

	m.captureRoles(c, roles)

	// A database's own word, while it is fresh.
	for _, p := range c.pods {
		r, d := roles[p.it.Metadata.Name], m.DB[k8sUID(p.it)]
		if r == nil || d.Err != "" || d.Role == "" || m.At.Sub(d.At) > k8sDBFresh {
			continue
		}
		r.Role, r.At = d.Role, d.At.UTC().Format(time.RFC3339)
		r.Text, r.Source = k8sReadingText(d), "asked the database"
		if n, _ := strconv.Atoi(d.Facts["size"]); n > 0 {
			r.Size = n
		}
	}

	m.markWriter(c, roles)

	for _, p := range c.pods {
		uid := k8sUID(p.it)
		if r := roles[p.it.Metadata.Name]; r != nil {
			out[uid] = *r
			continue
		}
		switch p.kind {
		case "proxy":
			label := map[string]string{"haproxy": "HAProxy", "proxysql": "ProxySQL", "router": "MySQL Router", "pgbouncer": "PgBouncer"}[p.proxy]
			r := k8sRole{Role: "proxy", Text: label, Source: "label " + compLabel, Pod: p.it.Metadata.Name, Cluster: c.uid}
			if p.proxy == "pgbouncer" {
				r.Source = "pod labels"
			}
			var w []string
			for _, v := range roles {
				if v.Writer {
					w = append(w, v.Pod)
				}
			}
			if len(w) == 1 && p.ready {
				r.Text += " · writes go to " + w[0]
			} else if len(w) == 0 && p.ready {
				r.Text += " · no member takes writes"
			}
			out[uid] = r
		case "mongos":
			out[uid] = k8sRole{Role: "mongos", Text: "Router (mongos)", Source: "label " + compLabel, Pod: p.it.Metadata.Name, Cluster: c.uid}
		}
	}
}

// markWriter puts the writer mark: on the ready primary the write Service answers with, on the
// member the proxies send writes to for PXC.
func (m *k8sMoment) markWriter(c *k8sDBCluster, roles map[string]*k8sRole) {
	if c.engine == "pxc" {
		m.markPXCWriter(c, roles)
		return
	}
	svc := m.writeService(c)
	serving, _ := m.slicePods(c.ns, svc)
	for _, p := range c.pods {
		r := roles[p.it.Metadata.Name]
		if r == nil || r.Role != "primary" || p.kind == "config" || !p.ready {
			continue
		}
		if svc == "" {
			r.Writer = true
		} else if serving[r.Pod] {
			r.Writer = true
			r.Source += ", and Service " + svc + " answers with it"
		}
	}
	// The operator has not moved the label yet but the Service has: the Service is what clients reach.
	if svc != "" {
		for _, r := range roles {
			if r.Writer {
				return
			}
		}
		var one *k8sRole
		n := 0
		for name, ok := range serving {
			if r := roles[name]; ok && r != nil && r.At == "" {
				one = r
				n++
			}
		}
		if n == 1 {
			one.Writer, one.Role, one.Source = true, "primary", "Service "+svc+" answers with it"
			one.Text = strings.Replace(one.Text, "Replica", "Primary", 1)
		}
	}
}

// markPXCWriter follows the proxy in front of a PXC cluster. Every member takes writes; the
// operator's proxies send them to one:
//
//	HAProxy   member 0 while it is up, then the backups from the highest number down
//	          (haproxy_add_pxc_nodes.sh sorts them --version-sort -r)
//	ProxySQL  the highest weight: member 0, then the lowest number (proxysql_add_pxc_nodes.sh)
func (m *k8sMoment) markPXCWriter(c *k8sDBCluster, roles map[string]*k8sRole) {
	proxy, proxyReady := "", false
	var said map[string]string
	var saidAt time.Time
	for _, p := range c.pods {
		if p.kind != "proxy" || p.proxy != "haproxy" && p.proxy != "proxysql" {
			continue
		}
		proxy, proxyReady = p.proxy, proxyReady || p.ready
		if d := m.DB[k8sUID(p.it)]; d.Err == "" && d.Facts["writer"] != "" && m.At.Sub(d.At) <= k8sDBFresh && d.At.After(saidAt) {
			said, saidAt = d.Facts, d.At
		}
	}
	if proxy == "" {
		for _, r := range roles {
			r.Text += " · takes writes"
		}
		return
	}
	label := map[string]string{"haproxy": "HAProxy", "proxysql": "ProxySQL"}[proxy]
	if said != nil {
		if r := roles[said["writer"]]; r != nil {
			r.Writer, r.At = true, saidAt.UTC().Format(time.RFC3339)
			r.Source += "; the writer is the one " + label + " says it sends writes to"
			return
		}
	}
	if !proxyReady {
		return
	}
	var ready []k8sDBPod
	for _, p := range c.pods {
		if p.kind == "pxc" && p.ready {
			ready = append(ready, p)
		}
	}
	if len(ready) == 0 {
		return
	}
	sort.Slice(ready, func(i, j int) bool {
		a, b := ready[i].ordinal, ready[j].ordinal
		if a == 0 || b == 0 {
			return a == 0 && b != 0
		}
		if proxy == "haproxy" {
			return a > b
		}
		return a < b
	})
	r := roles[ready[0].it.Metadata.Name]
	r.Writer = true
	rule := "its order: member 0 while it is ready, then the highest number"
	if proxy == "proxysql" {
		rule = "its weights: member 0 while it is ready, then the lowest number"
	}
	r.Source += "; the writer follows from " + label + " and " + rule
}

// captureRoles adds what the collector's files say: Galera's saved state and pt-mysql-summary for
// PXC, `patronictl list` and pg_gather for the PostgreSQL operators.
func (m *k8sMoment) captureRoles(c *k8sDBCluster, roles map[string]*k8sRole) {
	if m.Files == nil {
		return
	}
	for _, p := range c.pods {
		r := roles[p.it.Metadata.Name]
		if r == nil {
			continue
		}
		dir := c.ns + "/" + r.Pod + "/"
		switch c.engine {
		case "pxc":
			f := opFiles{}
			for _, name := range []string{dir + "var/lib/mysql/grastate.dat", dir + "var/lib/mysql/gvwstate.dat", dir + "summary.txt"} {
				if b := m.Files(name); len(b) > 0 {
					f[name] = b
				}
			}
			if len(f) == 0 {
				continue
			}
			var om opModel
			parseOpGalera(&om, f)
			parseOpPodSummaries(&om, f)
			var says, from []string
			// Its size and commit numbers in summary.txt are rates per day, not values: left alone.
			if len(om.PodSummaries) > 0 {
				if v := om.PodSummaries[0].Facts["wsrep_local_state_comment"]; v != "" && strings.Trim(v, "0123456789") != "" {
					says, from = append(says, v), append(from, "summary.txt")
				}
			}
			if len(om.Galera) > 0 {
				g := om.Galera[0]
				switch {
				case g.HasView:
					says = append(says, "in the cluster's view")
					from = append(from, "gvwstate.dat")
				case g.SafeToBootstrap:
					says = append(says, "stopped last, may start the cluster")
					from = append(from, "grastate.dat")
				case g.Seqno != "" && g.Seqno != "-1":
					says = append(says, "stopped at "+g.Seqno)
					from = append(from, "grastate.dat")
				}
			}
			if len(says) > 0 {
				r.Text = "Member · " + strings.Join(says, ", ")
				r.Source = strings.Join(from, " and ")
			}
		case "pg":
			if g := k8sPGGather(m.Files(dir + "summary.txt")); g["recovery"] != "" {
				r.Role = map[string]string{"f": "primary", "t": "replica"}[g["recovery"]]
				r.Text, r.Source = k8sUpper(r.Role)+" · timeline "+orDefault(g["timeline"], "unknown"), "pg_gather, in the capture"
			}
			// Every pod's file lists the whole cluster; its own is read for its own line.
			for _, row := range k8sPatroniList(m.Files(dir + "patronictl-list.log")) {
				if row.member != r.Pod {
					continue
				}
				r.Role = map[string]string{"leader": "primary", "standby leader": "primary"}[strings.ToLower(row.role)]
				if r.Role == "" {
					r.Role = "replica"
				}
				r.Text = k8sUpper(r.Role) + " · " + row.state
				if row.lag != "" && r.Role == "replica" {
					r.Text += ", " + row.lag + " MB behind"
				}
				if !p.ready {
					r.Text += ", not ready"
				}
				r.Source = "patronictl list, in the capture"
			}
		}
	}
}

// k8sPGGather is the row pg_gather writes about the server itself.
func k8sPGGather(b []byte) map[string]string {
	_, rest, ok := strings.Cut(string(b), "COPY pg_gather (")
	if !ok {
		return nil
	}
	head, rest, ok := strings.Cut(rest, ") FROM stdin;\n")
	if !ok {
		return nil
	}
	row, _, _ := strings.Cut(rest, "\n")
	out := map[string]string{}
	cells := strings.Split(row, "\t")
	for i, c := range strings.Split(head, ",") {
		if i < len(cells) && cells[i] != `\N` {
			out[strings.TrimSpace(c)] = cells[i]
		}
	}
	return out
}

type k8sPatroniRow struct{ member, role, state, lag string }

// k8sPatroniList reads the table `patronictl list` prints. Columns are found by their heading:
// they differ between versions.
func k8sPatroniList(b []byte) []k8sPatroniRow {
	var out []k8sPatroniRow
	col := map[string]int{}
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimSpace(ln)
		if !strings.HasPrefix(ln, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(ln, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if len(col) == 0 {
			for i, h := range cells {
				h = strings.ToLower(h)
				switch {
				case strings.HasPrefix(h, "replay lag") || strings.HasPrefix(h, "lag in"):
					col["lag"] = i
				default:
					col[h] = i
				}
			}
			continue
		}
		get := func(k string) string {
			if i, ok := col[k]; ok && i < len(cells) {
				return cells[i]
			}
			return ""
		}
		if get("member") != "" {
			out = append(out, k8sPatroniRow{get("member"), get("role"), get("state"), get("lag")})
		}
	}
	return out
}

func k8sUpper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// k8sReadingText is a database's answer as the card prints it.
func k8sReadingText(d k8sDBReading) string {
	parts := []string{orDefault(d.Facts["state"], k8sUpper(d.Role))}
	if s := d.Facts["size"]; s != "" {
		parts = append(parts, "cluster of "+s)
	}
	if s := d.Facts["lag"]; s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, " · ")
}

// ---------------------------------------------------------------- role changes

// k8sRoleChanges compares the roles of two moments and gives the journal's rows by object uid. A
// pod's own role is on the pod; who takes the writes and how many members the cluster has are on the
// cluster. A pod that appears or goes is a row already, so its role alone is not repeated; what that
// did to the writer is.
func k8sRoleChanges(prev, now map[string]k8sRole) map[string][]k8sChange {
	out := map[string][]k8sChange{}
	for uid, n := range now {
		p, was := prev[uid]
		// "member" is a role not known yet: a new pod before its label, a status being rewritten.
		if !was || p.Role == n.Role || p.Role == "" || n.Role == "" || p.Role == "member" || n.Role == "member" {
			continue
		}
		out[uid] = []k8sChange{{Key: "Role", From: p.Role, To: n.Role}}
	}
	pw, nw := k8sWriters(prev), k8sWriters(now)
	for key, to := range nw.writer {
		from, was := pw.writer[key]
		if !was || from == to {
			continue
		}
		name := "Writer"
		if key.set != "" {
			name = "Writer of " + key.set
		}
		tone := ""
		if to == "" {
			tone = toneBad
		}
		out[key.cluster] = append(out[key.cluster], k8sChange{Key: name, From: orDefault(from, k8sNoWriter), To: orDefault(to, k8sNoWriter), Tone: tone})
	}
	for key, to := range nw.size {
		// Only what the database counts itself. The operator's number is what was asked for, and that
		// change has its own row.
		if from := pw.size[key]; key.asked && from > 0 && to > 0 && from != to {
			name := "Cluster size"
			if key.set != "" {
				name = "Size of " + key.set
			}
			out[key.cluster] = append(out[key.cluster], k8sChange{Key: name, From: strconv.Itoa(from), To: strconv.Itoa(to)})
		}
	}
	for _, ch := range out {
		sort.Slice(ch, func(i, j int) bool { return ch[i].Key > ch[j].Key })
	}
	return out
}

// k8sNoWriter is the Writer's value while no member takes writes.
const k8sNoWriter = "none"

type k8sWriterKey struct{ cluster, set string }

type k8sSizeKey struct {
	k8sWriterKey
	asked bool // counted by the database, not by the operator
}

type k8sWriterView struct {
	writer map[k8sWriterKey]string
	size   map[k8sSizeKey]int
}

// k8sWriters is who takes the writes of each cluster, "" where nobody does. A cluster that has no
// single writer (PXC without a proxy) is not in it.
func k8sWriters(roles map[string]k8sRole) k8sWriterView {
	v := k8sWriterView{map[k8sWriterKey]string{}, map[k8sSizeKey]int{}}
	single := map[string]bool{}
	for _, r := range roles {
		if r.Writer || r.Role == "proxy" || r.Role == "primary" || r.Role == "replica" || r.Role == "secondary" {
			single[r.Cluster] = true
		}
	}
	names := map[k8sWriterKey][]string{}
	for _, r := range roles {
		if r.Role == "proxy" || r.Role == "mongos" || r.Set == "config servers" {
			continue
		}
		k := k8sWriterKey{r.Cluster, r.Set}
		// Members may disagree for a moment; the smallest is the one that lost sight of another.
		sk := k8sSizeKey{k, r.At != ""}
		if n := v.size[sk]; r.Size > 0 && (n == 0 || r.Size < n) {
			v.size[sk] = r.Size
		}
		if !single[r.Cluster] {
			continue
		}
		if _, ok := v.writer[k]; !ok {
			v.writer[k] = ""
		}
		if r.Writer {
			names[k] = append(names[k], r.Pod)
		}
	}
	for k, n := range names {
		sort.Strings(n)
		v.writer[k] = strings.Join(n, ", ")
	}
	return v
}
