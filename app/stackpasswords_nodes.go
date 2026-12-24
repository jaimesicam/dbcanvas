package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// stackpasswords_nodes.go — the accounts of a stack's ordinary nodes, for stackpasswords.go.
//
// They come from Deployment.Secrets: what the node was built with, whatever the settings say
// now. A node deployed by an older version did not record a few (PMM's own account on a MySQL,
// PostgreSQL or Valkey server, and most of an All-in-One node's). Those are worked out the way
// the provisioner did, and say so (stackPwFromSettings).
//
// Which accounts exist is each type's provisioning script, not its secrets struct: one struct
// serves the whole MySQL family, and not every member of the family is given every account.
//
// Left out: key files and private keys, which nobody types; the tokens DBCanvas calls Pager
// Panic and Cluster Cadet with, which their pages do not ask for; and what a simulator connects
// with, which is its target's account and listed there, or one of a database outside the stack.

const (
	stackPwFromSettings  = " (from the settings, not recorded)"
	stackPwUndeployedMsg = "Its passwords appear here after it is deployed."
	stackPwUnfinishedMsg = "Its setup has not finished, so some of these accounts may not exist yet."
)

// stackPwNode is one design node with what its deployment recorded.
type stackPwNode struct {
	n    designNode
	dep  Deployment
	cfg  stackPwConfig
	name string // the container `docker exec` takes; "" for a VM
	oidc string // the password of the sample Keycloak users made for this node
	// mongoPanel tells whether a MongoDB of the stack has this account of MClusterAdmin.
	mongoPanel func(user, password string) bool
}

// stackPwConfig is what the accounts depend on, across the types' deployment configs.
type stackPwConfig struct {
	MonitoredBy     string    `json:"monitoredBy"`
	BackupRepo      string    `json:"backupRepo"`
	BackendKind     string    `json:"backendKind"`
	OIDCSampleUsers string    `json:"oidcSampleUsers"`
	OIDC            *oidcInfo `json:"oidc"`
	AdminUser       string    `json:"adminUser"`
	VNCUser         string    `json:"vncUser"`
	User            string    `json:"user"`
	HTTPPort        int       `json:"httpPort"`
	HTTPSPort       int       `json:"httpsPort"`
	WebPort         int       `json:"webPort"`
	WebmailPort     int       `json:"webmailPort"`
	ClusterSync     *pcsmSync `json:"clusterSync"`
}

// stackPwList collects a node's accounts. One account with two jobs is one row.
type stackPwList []stackPwAccount

func (l *stackPwList) add(x stackPwAccount) {
	if x.User == "" || x.Password == "" {
		return
	}
	for i, have := range *l {
		if have.User == x.User && have.Password == x.Password {
			(*l)[i].Use += "; " + x.Use
			(*l)[i].Internal = have.Internal && x.Internal
			return
		}
	}
	*l = append(*l, x)
}

// exec is a command run in the node's container, or "" where docker reaches none.
func (p stackPwNode) exec(command string) string {
	if p.name == "" {
		return ""
	}
	return "docker exec -it " + p.name + " " + command
}

// stackPwLink is a page a node publishes on the host. "localhost" is where the ports are
// published; a reader on another computer needs the host's name in its place.
func stackPwLink(scheme string, port int, path string) string {
	if port <= 0 {
		return ""
	}
	return fmt.Sprintf("%s://localhost:%d%s", scheme, port, path)
}

// stackPwReaders are the node types that hold accounts of their own.
var stackPwReaders = map[string]func(stackPwNode) stackPwList{
	"pxc": stackPwMySQL, "mysql": stackPwMySQL, "ps": stackPwMySQL, "innodb": stackPwMySQL,
	"mariadb": stackPwMySQL, "mariadbrepl": stackPwMySQL, "mariadbgalera": stackPwMySQL,
	"mysqlce": stackPwMySQL, "mysqlcerepl": stackPwMySQL, "mysqlceinnodb": stackPwMySQL,
	"pg": stackPwPostgres, "patroni": stackPwPostgres, "repmgr": stackPwPostgres,
	"pgstream": stackPwPostgres, "spock": stackPwPostgres,
	"psm": stackPwMongo, "psmrs": stackPwMongo, "psmdb": stackPwMongo,
	"valkey": stackPwValkey, "valkeycluster": stackPwValkey,
	"proxysql": stackPwProxySQL,
	"pmm":      stackPwPMM, "pmm2": stackPwPMM,
	"intranet": stackPwIntranet, "sambaad": stackPwSamba, "keycloak": stackPwKeycloak,
	"openbao": stackPwOpenBao, "seaweedfs": stackPwSeaweed, "ceph": stackPwCeph, "vnc": stackPwVNC,
	"mclusteradmin": stackPwPanel, "linuxclient": stackPwClusterSync,
}

// stackPwMayHaveNone are the types that have accounts only in some stacks, so nothing is
// promised about them before a deploy.
var stackPwMayHaveNone = map[string]bool{"mclusteradmin": true, "linuxclient": true}

// stackNodePasswords is the accounts of the stack's ordinary nodes, in the design's order.
func (a *App) stackNodePasswords(st Stack) ([]stackPwGroup, error) {
	deps, err := a.store.ListDeployments(st.ID)
	if err != nil {
		return nil, err
	}
	byNode := map[string]Deployment{}
	for _, d := range deps {
		byNode[d.NodeID] = d
	}
	doc := buildDoc(st)
	onMongo := map[[2]string]bool{}
	for _, n := range doc.Nodes {
		if distMongoType(n.Type) && byNode[n.ID].ContainerID != "" {
			var s mongoSecrets
			json.Unmarshal(byNode[n.ID].Secrets, &s)
			onMongo[[2]string{s.MCAUser, s.MCAPassword}] = true
			onMongo[[2]string{s.MCAReadOnlyUser, s.MCAReadOnlyPassword}] = true
		}
	}

	out := []stackPwGroup{}
	done := map[string]bool{}
	for _, n := range doc.Nodes {
		frame := frameByID(doc, n.FrameID)
		if isK8sDesignType(n.Type) || isK8sDesignType(frame.Type) || done[frame.ID] {
			continue
		}
		if n.Type == "aio" {
			out = append(out, stackPwAIO(n, byNode[n.ID])...)
			continue
		}
		members := []designNode{n}
		if frame.ID != "" {
			done[frame.ID] = true
			members = nil
			for _, m := range doc.Nodes {
				if m.FrameID == frame.ID {
					members = append(members, m)
				}
			}
			// The member to open and to sign in on: the router or the primary as designed.
			slices.SortStableFunc(members, func(x, y designNode) int { return stackPwEntry(x) - stackPwEntry(y) })
		}
		var nodes []stackPwNode
		for _, m := range members {
			if stackPwReaders[m.Type] == nil || m.Role == "arbitrator" { // garbd holds a vote and no accounts
				continue
			}
			nodes = append(nodes, newStackPwNode(m, byNode[m.ID], func(u, p string) bool { return onMongo[[2]string{u, p}] }))
		}
		out = append(out, stackPwGroups(frame, nodes)...)
	}
	return out, nil
}

func isK8sDesignType(t string) bool { return t == "k3d" || t == "kubeadm" }

func stackPwEntry(n designNode) int {
	if n.Role == "mongos" || n.Role == "primary" {
		return 0
	}
	return 1
}

func newStackPwNode(n designNode, d Deployment, onMongo func(user, password string) bool) stackPwNode {
	p := stackPwNode{n: n, dep: d, mongoPanel: onMongo}
	json.Unmarshal(d.Config, &p.cfg)
	// Not in the secrets struct of every type it is recorded for (persistSecretKey).
	var extra struct {
		Password string `json:"oidcSamplePassword"`
	}
	json.Unmarshal(d.Secrets, &extra)
	p.oidc = extra.Password
	if d.ContainerID != "" && !isLimaID(d.ContainerID) {
		p.name = deploymentContainerName(d)
	}
	return p
}

// stackPwGroups makes one group of the nodes whose accounts are the same. frame is empty for a
// node on its own. The group with the most members carries the cluster's name.
func stackPwGroups(frame designFrame, nodes []stackPwNode) []stackPwGroup {
	var out []stackPwGroup
	index := map[string]int{}
	for _, p := range nodes {
		accounts := stackPwList{}
		if p.dep.ContainerID != "" { // recorded before that too, for a node that is not there yet
			accounts = append(accounts, stackPwReaders[p.n.Type](p)...)
		}
		if len(accounts) == 0 && stackPwMayHaveNone[p.n.Type] {
			continue
		}
		key := p.n.Type
		for _, x := range accounts { // commands and links name the member, the rest is the account
			key += "\x00" + strings.Join([]string{x.User, x.Password, x.Use}, "\x01")
		}
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			g := stackPwGroup{ID: p.n.ID, Type: p.n.Type, FrameID: frame.ID, State: stackPwReady, Accounts: accounts}
			if len(accounts) == 0 {
				g.State, g.Note = stackPwUndeployed, stackPwUndeployedMsg
			}
			out = append(out, g)
		}
		out[i].NodeIDs = append(out[i].NodeIDs, p.n.ID)
		out[i].Nodes = append(out[i].Nodes, p.n.Label)
		if len(accounts) > 0 && !deployBuilt(p.dep) {
			out[i].Note = stackPwUnfinishedMsg
		}
	}
	most := 0
	for i := range out {
		if len(out[i].NodeIDs) > len(out[most].NodeIDs) {
			most = i
		}
	}
	for i := range out {
		g := &out[i]
		g.Name = strings.Join(g.Nodes, ", ")
		if frame.ID == "" {
			g.Kind = stackPwKind(g.Type, nodes[0].n.Distribution, false)
			continue
		}
		g.Kind = stackPwKind(frame.Type, frame.Distribution, true) + " · " + stackPwCount(len(g.NodeIDs), "node")
		if i == most {
			g.ID, g.Name, g.Type = frame.ID, frame.Label, frame.Type
		}
	}
	return out
}

func stackPwCount(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// stackPwKind names a type the way the library does.
func stackPwKind(typ, distribution string, frame bool) string {
	switch typ {
	case "pmm":
		return "PMM server"
	case "pmm2":
		return "PMM 2 server"
	}
	if s := distributionLabel(typ, distribution); s != typ {
		return s
	}
	entries := designCatalog().byNode
	if frame {
		entries = designCatalog().byFrm
	}
	if e := entries[typ]; e != nil {
		return e.Label
	}
	return typ
}

// ---------------------------------------------------------------- databases

// stackPwMySQLFamily are the accounts of a MySQL-family server. client is the command that
// reaches it, up to the account; orchestrator and clusterCheck are the two accounts not every
// member of the family is given.
func stackPwMySQLFamily(l *stackPwList, s pxcSecrets, client func(user string) string, orchestrator, clusterCheck bool) {
	add := func(user, password, use string, internal bool) {
		l.add(stackPwAccount{User: user, Password: password, Use: use, Internal: internal, Command: client(user)})
	}
	add(firstNonEmpty(s.RootUser, "root"), s.RootPassword, "administration, from the node itself only", false)
	add(firstNonEmpty(s.AdminUser, "admin"), s.AdminPassword, "administration, over the network too", false)
	add(s.AppUser, s.AppPassword, "applications", false)
	add(s.ReplUser, s.ReplPassword, "replication", true)
	add(s.MonitorUser, s.MonitorPassword, "monitoring, by ProxySQL", true)
	add(s.ClusterUser, s.ClusterPassword, "cluster administration", true)
	if clusterCheck {
		add(s.ClusterCheckUser, s.ClusterCheckPassword, "health checks for HAProxy, from the node itself only", true)
	}
	if orchestrator {
		add(s.OrchestratorUser, s.OrchestratorPassword, "Orchestrator", true)
	}
}

func stackPwMySQL(p stackPwNode) (l stackPwList) {
	var s pxcSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	client := "mysql"
	if strings.HasPrefix(p.n.Type, "mariadb") {
		client = "mariadb"
	}
	group := p.n.Type == "innodb" || p.n.Type == "mysqlceinnodb" // set up without mysqlBaselineScript
	stackPwMySQLFamily(&l, s, func(user string) string { return p.exec(client + " -u" + user + " -p") }, p.n.Type != "pxc" && !group, !group)
	if p.cfg.MonitoredBy != "" && len(l) > 0 {
		l.add(stackPwPMMAccount(s.PMMPassword, p.exec(client+" -upmm -p")))
	}
	stackPwOIDC(&l, p)
	return l
}

// stackPwPMMAccount is the account PMM reads a database with. A node deployed before its password was
// recorded shows the setting's, and says so.
func stackPwPMMAccount(recorded, command string) stackPwAccount {
	return stackPwAccount{User: "pmm", Password: pmmAccountPassword(recorded),
		Use: dexHeldPMM + stackPwUnrecorded(recorded), Internal: true, Command: command}
}

// stackPwUnrecorded is what an account's use ends with when its password was not recorded.
func stackPwUnrecorded(recorded string) string {
	if recorded == "" {
		return stackPwFromSettings
	}
	return ""
}

func stackPwPostgres(p stackPwNode) (l stackPwList) {
	var s pgSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	if s.SuperPassword == "" {
		return nil
	}
	// Over TCP: the socket takes the operating system's user and no password. -W because some
	// clusters trust the node's own address.
	client := func(user string) string {
		return p.exec("psql -h 127.0.0.1 -U " + user + " -d postgres -W")
	}
	l.add(stackPwAccount{User: s.Super(), Password: s.SuperPassword, Use: "administration", Command: client(s.Super())})
	if p.n.Type != "pg" && p.n.Type != "spock" { // a Spock mesh replicates as the superuser
		l.add(stackPwAccount{User: s.ReplUser, Password: s.ReplPassword, Use: "replication", Internal: true})
	}
	if p.cfg.MonitoredBy != "" {
		l.add(stackPwPMMAccount(s.PMMPassword, client("pmm")))
	}
	stackPwOIDC(&l, p)
	return l
}

func stackPwMongo(p stackPwNode) (l stackPwList) {
	var s mongoSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	add := func(user, password, use string, internal bool) {
		l.add(stackPwAccount{User: user, Password: password, Use: use, Internal: internal,
			Command: p.exec("mongosh --authenticationDatabase admin -u " + user + " -p")})
	}
	add(firstNonEmpty(s.AdminUser, "admin"), s.AdminPassword, "administration", false)
	add(s.MCAUser, s.MCAPassword, "administration through MClusterAdmin", false)
	add(s.MCAReadOnlyUser, s.MCAReadOnlyPassword, "MClusterAdmin, reading only", false)
	// Both passwords are recorded on every MongoDB, and the accounts made only where they are used.
	if p.cfg.MonitoredBy != "" {
		add(s.PMMUser, s.PMMPassword, dexHeldPMM, true)
	}
	if p.cfg.BackupRepo != "" {
		add(s.PBMUser, s.PBMPassword, dexHeldPBM, true)
	}
	add(s.SearchUser, s.SearchPassword, "vector search, by mongot", true)
	stackPwOIDC(&l, p)
	return l
}

// stackPwOIDC adds the sample Keycloak users made for signing in to this node.
func stackPwOIDC(l *stackPwList, p stackPwNode) {
	var users []string
	if p.cfg.OIDC != nil {
		users = p.cfg.OIDC.Users
	}
	for _, u := range strings.Split(p.cfg.OIDCSampleUsers, ",") { // "alice (dbadmins), bob (developers)"
		if f := strings.Fields(u); len(f) > 0 {
			users = append(users, f[0])
		}
	}
	for _, u := range users {
		l.add(stackPwAccount{User: u, Password: p.oidc, Use: "signing in through Keycloak (a sample user there)"})
	}
}

func stackPwValkey(p stackPwNode) (l stackPwList) {
	var s valkeySecrets
	json.Unmarshal(p.dep.Secrets, &s)
	if s.Password == "" {
		return nil
	}
	l.add(stackPwAccount{User: "default", Password: s.Password, Use: "administration and applications", Command: p.exec("valkey-cli --askpass")})
	if p.cfg.MonitoredBy != "" {
		l.add(stackPwPMMAccount(s.PMMPassword, p.exec("valkey-cli --user pmm --askpass")))
	}
	return l
}

func stackPwProxySQL(p stackPwNode) (l stackPwList) {
	var s proxysqlSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	admin := p.exec(fmt.Sprintf("mysql -h127.0.0.1 -P%d -u%s -p", proxysqlAdminPort, s.AdminUser))
	app := p.exec(fmt.Sprintf("mysql -h127.0.0.1 -P%d -u%s -p", proxysqlMySQLPort, s.AppUser))
	if p.cfg.BackendKind == proxysqlPGBackendKind {
		admin = p.exec(fmt.Sprintf("psql -h 127.0.0.1 -p %d -U %s -d admin -W", proxysqlPGAdminPort, s.AdminUser))
		app = p.exec(fmt.Sprintf("psql -h 127.0.0.1 -p %d -U %s -d postgres -W", proxysqlPGPort, s.AppUser))
	}
	l.add(stackPwAccount{User: s.AdminUser, Password: s.AdminPassword, Use: "ProxySQL's admin interface", Command: admin})
	l.add(stackPwAccount{User: s.AppUser, Password: s.AppPassword, Use: "applications, through ProxySQL", Command: app})
	l.add(stackPwAccount{User: s.MonitorUser, Password: s.MonitorPassword, Use: "health checks of the databases behind it (their account)", Internal: true})
	l.add(stackPwAccount{User: s.ClusterUser, Password: s.ClusterPassword, Use: "administration of the databases behind it (their account)", Internal: true})
	return l
}

// ---------------------------------------------------------------- services

func stackPwPMM(p stackPwNode) (l stackPwList) {
	var s pmmSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	link := firstNonEmpty(stackPwLink("https", p.cfg.HTTPSPort, "/"), stackPwLink("http", p.cfg.HTTPPort, "/"))
	l.add(stackPwAccount{User: s.AdminUser, Password: s.AdminPassword, Use: "PMM's web interface and API", Link: link})
	if p.cfg.OIDC != nil && p.cfg.OIDC.Enabled { // pmmConfigureOIDC makes these two
		for _, u := range []string{"alice", "bob"} {
			l.add(stackPwAccount{User: u, Password: firstNonEmpty(p.oidc, keycloakUserPassword()),
				Use: "signing in through Keycloak (a sample user there)" + stackPwUnrecorded(p.oidc)})
		}
	}
	return l
}

func stackPwIntranet(p stackPwNode) (l stackPwList) {
	var s nodeSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	l.add(stackPwAccount{User: s.LDAPAdminDN, Password: s.LDAPAdminPassword, Use: "the OpenLDAP directory's administrator",
		Command: p.exec("ldapwhoami -x -D '" + s.LDAPAdminDN + "' -W")})
	l.add(stackPwAccount{User: s.MailAdminUser, Password: s.MailAdminPassword, Use: "webmail, IMAP and SMTP",
		Link: stackPwLink("http", p.cfg.WebmailPort, "/")})
	return l
}

func stackPwSamba(p stackPwNode) (l stackPwList) {
	var s sambaSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	admin := firstNonEmpty(p.cfg.AdminUser, "Administrator")
	l.add(stackPwAccount{User: admin, Password: s.AdminPassword, Use: "the domain's administrator",
		Command: p.exec("smbclient //localhost/sysvol -U " + admin)})
	l.add(stackPwAccount{User: "ldapbind", Password: s.BindPassword, Use: "looking users up, by the databases that sign in with LDAP", Internal: true})
	return l
}

func stackPwKeycloak(p stackPwNode) (l stackPwList) {
	var s keycloakSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	admin := firstNonEmpty(p.cfg.AdminUser, "admin")
	// No link: the console is on the stack's network only, which a VNC node's browser reaches.
	l.add(stackPwAccount{User: admin, Password: s.AdminPassword, Use: "the admin console, opened from the stack's network",
		Command: p.exec(fmt.Sprintf("/opt/keycloak/bin/kcadm.sh config credentials --server http://localhost:%d --realm master --user %s", keycloakHTTPPort, admin))})
	return l
}

func stackPwOpenBao(p stackPwNode) (l stackPwList) {
	var s openbaoSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	// A login shell has the server's address and CA (openbaoProfile).
	l.add(stackPwAccount{User: "root token", Password: s.RootToken, Use: "administration", Command: p.exec("bash -lc 'bao login'")})
	for i, k := range s.UnsealKeys {
		l.add(stackPwAccount{User: fmt.Sprintf("unseal key %d", i+1), Password: k,
			Use: fmt.Sprintf("unsealing after a restart, any %d of the %d", s.Threshold, len(s.UnsealKeys)), Internal: true,
			Command: p.exec("bash -lc 'bao operator unseal'")})
	}
	return l
}

func stackPwSeaweed(p stackPwNode) (l stackPwList) {
	var s seaweedSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	l.add(stackPwAccount{User: s.AccessKey, Password: s.SecretKey, Use: "S3: the access key and its secret key"})
	return l
}

func stackPwCeph(p stackPwNode) (l stackPwList) {
	var s cephSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	l.add(stackPwAccount{User: firstNonEmpty(p.cfg.User, cephUser), Password: s.UserKey, Use: "Kubernetes volumes, by Ceph CSI", Internal: true})
	return l
}

func stackPwVNC(p stackPwNode) (l stackPwList) {
	var s vncSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	l.add(stackPwAccount{User: firstNonEmpty(p.cfg.VNCUser, vncDefedUser), Password: s.VNCPassword, Use: "the desktop, and sudo on it",
		Link: stackPwLink("http", p.cfg.WebPort, "/vnc.html")})
	return l
}

// stackPwPanel is what MClusterAdmin is signed in to with: two accounts of the databases, which
// the panel records whether or not a MongoDB was asked to make them. Only those made are listed.
func stackPwPanel(p stackPwNode) (l stackPwList) {
	var s mcaSecrets
	json.Unmarshal(p.dep.Secrets, &s)
	link := stackPwLink("http", p.cfg.HTTPPort, "/")
	add := func(user, password, use string) {
		if p.mongoPanel(user, password) {
			l.add(stackPwAccount{User: user, Password: password, Use: use, Link: link})
		}
	}
	add(s.AdminUser, s.AdminPassword, "connecting the panel to a MongoDB (its account)")
	add(s.ReadOnlyUser, s.ReadOnlyPassword, "the same, reading only (its account)")
	return l
}

// stackPwClusterSync is what a Linux Client's Cluster Sync connects with, once one was started.
func stackPwClusterSync(p stackPwNode) (l stackPwList) {
	var s struct {
		Source string `json:"pcsmSourcePassword"`
		Target string `json:"pcsmTargetPassword"`
	}
	json.Unmarshal(p.dep.Secrets, &s)
	if c := p.cfg.ClusterSync; c != nil {
		l.add(stackPwAccount{User: c.Source.User, Password: s.Source, Use: "Cluster Sync, reading " + c.Source.Label, Internal: true})
		l.add(stackPwAccount{User: c.Target.User, Password: s.Target, Use: "Cluster Sync, writing " + c.Target.Label, Internal: true})
	}
	return l
}

// ---------------------------------------------------------------- All in One

// stackPwAIO is an All-in-One node's accounts, a group for each database or cluster in it.
//
// They are what the node recorded when it was deployed (aio_secrets.go). An older node recorded
// only the MySQL family's, which its proxies use too; its other engines' come from the settings.
func stackPwAIO(n designNode, d Deployment) []stackPwGroup {
	p := newStackPwNode(n, d, nil)
	base := stackPwGroup{ID: n.ID, Name: n.Label, Kind: stackPwKind("aio", "", false), Type: "aio",
		NodeIDs: []string{n.ID}, Nodes: []string{n.Label}, State: stackPwUndeployed, Note: stackPwUndeployedMsg, Accounts: []stackPwAccount{}}
	designed := map[string]aioInstance{}
	hasAccounts := false
	for _, in := range n.AIOInstances {
		designed[aioSanitizeInst(in.Name)] = in
		hasAccounts = hasAccounts || aioClientFor(aioFamilyOf(in.Kind)) != "sh" // HAProxy and Orchestrator have no accounts
	}
	if d.ContainerID == "" || len(d.Secrets) == 0 {
		if hasAccounts {
			return []stackPwGroup{base}
		}
		return nil
	}
	var cfg aioConfig
	json.Unmarshal(d.Config, &cfg)
	count := map[string]int{}
	first := []aioInstanceRuntime{}
	for _, m := range cfg.Instances {
		key := firstNonEmpty(m.Group, m.Inst)
		if m.Ready && count[key] == 0 {
			first = append(first, m)
		}
		count[key]++
	}
	var out []stackPwGroup
	for _, m := range first {
		key := firstNonEmpty(m.Group, m.Inst)
		l := stackPwAIOAccounts(p, m, designed[key])
		if len(l) == 0 {
			continue
		}
		g := base
		g.ID, g.Name, g.State, g.Note, g.Accounts = aioJoinTarget(n.ID, key), n.Label+" / "+key, stackPwReady, "", l
		if k, ok := aioKindOf(m.Kind); ok {
			g.Kind = k.Label
		}
		if m.Group != "" {
			g.Kind += " · " + stackPwCount(count[key], "member")
		}
		out = append(out, g)
	}
	if len(out) == 0 && hasAccounts {
		return []stackPwGroup{base}
	}
	return out
}

func stackPwAIOAccounts(p stackPwNode, m aioInstanceRuntime, in aioInstance) (l stackPwList) {
	s := aioSecretsOf(p.dep)
	add := func(user, password, use string, internal bool, command string) {
		l.add(stackPwAccount{User: user, Password: password, Use: use, Internal: internal, Command: p.exec(command)})
	}
	switch aioFamilyOf(m.Kind) {
	case famMySQL:
		client := "mysql"
		if aioIsMariaDB(aioMySQLFlavorOfKind(m.Kind)) {
			client = "mariadb"
		}
		client += " --no-defaults --socket=" + aioLayout(m.Inst, m.Kind, m.Ports).Sock
		stackPwMySQLFamily(&l, s.pxcSecrets, func(user string) string { return p.exec(client + " -u" + user + " -p") }, true, false)
		if in.PMMNodeID != "" {
			add("pmm", s.pmmAccount(), dexHeldPMM, true, client+" -upmm -p")
		}
	case famPG:
		pg, _ := s.pg()
		note := stackPwUnrecorded(s.PGSuperPassword)
		psql := "psql"
		if dir := aioPGBinForInstance(p.dep, m); dir != "" {
			psql = dir + "/psql"
		}
		add(pg.Super(), pg.SuperPassword, "administration"+note, false,
			fmt.Sprintf("%s -h 127.0.0.1 -p %d -U %s -d postgres -W", psql, m.Ports.Client, pg.Super()))
		if m.Kind == "patroni" || m.Kind == "repmgr" {
			l.add(stackPwAccount{User: pg.ReplUser, Password: pg.ReplPassword, Use: "replication" + note, Internal: true})
		}
	case famMongo:
		user, password, _ := s.mongoAdmin()
		add(user, password, "administration"+stackPwUnrecorded(s.MongoAdminPassword), false,
			fmt.Sprintf("mongosh --port %d --authenticationDatabase admin -u %s -p", m.Ports.Client, user))
	case famValkey:
		password, _ := s.valkey()
		add("default", password, "administration and applications"+stackPwUnrecorded(s.ValkeyPassword), false,
			fmt.Sprintf("valkey-cli -p %d --askpass", m.Ports.Client))
		if in.PMMNodeID != "" {
			add("pmm", s.pmmAccount(), dexHeldPMM, true, fmt.Sprintf("valkey-cli -p %d --user pmm --askpass", m.Ports.Client))
		}
	case famProxy:
		// Here the admin interface's account is the cluster one (aioProxySQLCnf).
		client := "mysql --no-defaults -h127.0.0.1 -P%d -u%s -p"
		add(s.ClusterUser, s.ClusterPassword, "ProxySQL's admin interface", false, fmt.Sprintf(client, m.Ports.Admin, s.ClusterUser))
		add(s.AppUser, s.AppPassword, "applications, through ProxySQL", false, fmt.Sprintf(client, m.Ports.Client, s.AppUser))
		l.add(stackPwAccount{User: s.MonitorUser, Password: s.MonitorPassword, Use: "health checks of the databases behind it (their account)", Internal: true})
	}
	return l
}
