package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// stackPwDeploy is one node's deployment in a test stack.
type stackPwDeploy struct {
	node            string
	config, secrets any
	vm              bool
	state           string
}

func stackPwTestGroups(t *testing.T, design string, deps ...stackPwDeploy) []stackPwGroup {
	t.Helper()
	a := newTestApp(t)
	st, err := a.store.CreateStack("lab", ttlLongest, nil, []byte(design))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deps {
		id := "c0" + d.node
		if d.vm {
			id = limaPrefix + d.node
		}
		if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: d.node, ContainerID: id,
			State: firstNonEmpty(d.state, DeployRunning), Config: mustJSON(d.config), Secrets: mustJSON(d.secrets)}); err != nil {
			t.Fatal(err)
		}
	}
	groups, err := a.stackNodePasswords(st)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, g := range groups {
		if ids[g.ID] || g.Name == "" || g.Kind == "" || g.Accounts == nil || len(g.NodeIDs) != len(g.Nodes) {
			t.Errorf("a group without its own id, a name, a kind, accounts or nodes: %+v", g)
		}
		ids[g.ID] = true
		for _, x := range g.Accounts {
			for _, y := range g.Accounts {
				if strings.Contains(x.Command, y.Password) || strings.Contains(x.Link, y.Password) {
					t.Errorf("%s: %q holds the password of %s", g.Name, x.Command+x.Link, y.User)
				}
			}
		}
	}
	return groups
}

func stackPwFind(t *testing.T, g stackPwGroup, user string) stackPwAccount {
	t.Helper()
	for _, x := range g.Accounts {
		if x.User == user {
			return x
		}
	}
	t.Fatalf("%s lists no %q: %+v", g.Name, user, g.Accounts)
	return stackPwAccount{}
}

func stackPwUsers(g stackPwGroup) (out []string) {
	for _, x := range g.Accounts {
		out = append(out, x.User)
	}
	return out
}

func stackPwTestMySQL(mark string) pxcSecrets {
	s := mysqlFamilySecrets()
	v := reflect.ValueOf(&s).Elem()
	for i := range v.NumField() {
		if strings.HasSuffix(v.Type().Field(i).Name, "Password") {
			v.Field(i).SetString("Pw~" + mark + v.Type().Field(i).Name)
		}
	}
	return s
}

const stackPwTestDesign = `{"frames":[{"id":"f1","type":"pxc","label":"orders"},{"id":"k1","type":"k3d","label":"kube"}],
 "nodes":[{"id":"in","type":"intranet","label":"intranet"},
  {"id":"x1","type":"pxc","label":"pxc-1","frameId":"f1"},{"id":"x2","type":"pxc","label":"pxc-2","frameId":"f1"},
  {"id":"x3","type":"pxc","label":"pxc-3","frameId":"f1"},{"id":"xa","type":"pxc","label":"garbd","frameId":"f1","role":"arbitrator"},
  {"id":"ps","type":"proxysql","label":"proxy"},{"id":"pm","type":"pmm","label":"pmm"},
  {"id":"ha","type":"haproxy","label":"ha"},{"id":"k","type":"k3d","label":"k3s-1","frameId":"k1"}]}`

func stackPwTestDeploys() []stackPwDeploy {
	my := stackPwTestMySQL("rec")
	pxc := map[string]any{"monitoredBy": "pmm.example.net"}
	return []stackPwDeploy{
		{node: "in", config: nodeConfig{WebmailPort: 18080}, secrets: nodeSecrets{Domain: "example.net", LDAPAdminDN: "cn=admin,dc=example,dc=net",
			LDAPAdminPassword: "Pw~ldap", MailAdminUser: "admin@example.net", MailAdminPassword: "Pw~mail"}},
		{node: "x1", config: pxc, secrets: my}, {node: "x2", config: pxc, secrets: my}, {node: "x3", config: pxc, secrets: my}, {node: "xa", config: pxc, secrets: my},
		{node: "ps", config: proxysqlConfig{BackendKind: "pxc"}, secrets: proxysqlSecrets{AdminUser: "admin", AdminPassword: "Pw~padmin",
			AppUser: my.AppUser, AppPassword: my.AppPassword, MonitorUser: my.MonitorUser, MonitorPassword: my.MonitorPassword,
			ClusterUser: my.ClusterUser, ClusterPassword: my.ClusterPassword}},
		{node: "pm", config: pmmConfig{HTTPSPort: 18443, HTTPPort: 18081}, secrets: pmmSecrets{AdminUser: "admin", AdminPassword: "Pw~pmm"}},
		{node: "k", config: map[string]any{}, secrets: map[string]string{"password": "Pw~k3s"}},
	}
}

func TestStackNodePasswordsGroups(t *testing.T) {
	// Not what the nodes were built with, so not what is listed.
	t.Setenv("MYSQL_ROOT_PASSWORD", "today")
	t.Setenv("PMM_ADMIN_PASSWORD", "today")
	groups := stackPwTestGroups(t, stackPwTestDesign, stackPwTestDeploys()...)
	var got []string
	for _, g := range groups {
		got = append(got, g.Name+" | "+g.Kind+" | "+g.State+" | "+strings.Join(g.NodeIDs, ","))
	}
	want := []string{"intranet | Intranet | ready | in", "orders | PXC · 3 nodes | ready | x1,x2,x3",
		"proxy | ProxySQL | ready | ps", "pmm | PMM server | ready | pm"}
	if !slices.Equal(got, want) {
		t.Fatalf("groups:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	pxc := groups[1]
	if pxc.ID != "f1" || pxc.FrameID != "f1" || pxc.Type != "pxc" {
		t.Errorf("the cluster's group: %+v", pxc)
	}
	root := stackPwFind(t, pxc, "root")
	if root.Password != "Pw~recRootPassword" || root.Internal || !strings.HasPrefix(root.Command, "docker exec -it ") || !strings.HasSuffix(root.Command, "-x1 mysql -uroot -p") {
		t.Errorf("root: %+v", root)
	}
	for _, u := range []string{"repl", "monitor", "cluster", "clustercheck", "pmm"} {
		if !stackPwFind(t, pxc, u).Internal {
			t.Errorf("%s is not marked internal", u)
		}
	}
	if slices.Contains(stackPwUsers(pxc), "orchestrator") {
		t.Error("PXC lists orchestrator, which it is not given")
	}
	if x := stackPwFind(t, groups[3], "admin"); x.Link != "https://localhost:18443/" {
		t.Errorf("PMM's link: %q", x.Link)
	}
	if x := stackPwFind(t, groups[0], "admin@example.net"); x.Link != "http://localhost:18080/" {
		t.Errorf("webmail's link: %q", x.Link)
	}
	if x := stackPwFind(t, groups[2], "admin"); !strings.HasSuffix(x.Command, "mysql -h127.0.0.1 -P6032 -uadmin -p") {
		t.Errorf("ProxySQL's admin: %q", x.Command)
	}
}

func TestStackNodePasswordsMembersThatDiffer(t *testing.T) {
	deps := stackPwTestDeploys()
	deps[3].secrets = stackPwTestMySQL("later") // x3, added after the passwords changed
	groups := stackPwTestGroups(t, stackPwTestDesign, deps...)
	if g := groups[1]; g.Name != "orders" || !slices.Equal(g.NodeIDs, []string{"x1", "x2"}) || g.Kind != "PXC · 2 nodes" {
		t.Errorf("the members that agree: %+v", g)
	}
	if g := groups[2]; g.Name != "pxc-3" || g.FrameID != "f1" || stackPwFind(t, g, "root").Password != "Pw~laterRootPassword" {
		t.Errorf("the member that differs: %+v", g)
	}
}

func TestStackNodePasswordsUndeployed(t *testing.T) {
	groups := stackPwTestGroups(t, stackPwTestDesign)
	if len(groups) != 4 {
		t.Fatalf("%d groups, want the four with accounts: %+v", len(groups), groups)
	}
	for _, g := range groups {
		if g.State != stackPwUndeployed || g.Note == "" || len(g.Accounts) != 0 {
			t.Errorf("%s: %+v", g.Name, g)
		}
	}
	one := `{"nodes":[{"id":"m","type":"mclusteradmin","label":"panel"},{"id":"l","type":"linuxclient","label":"box"},{"id":"s","type":"stocksim","label":"sim"}]}`
	if g := stackPwTestGroups(t, one); len(g) != 0 {
		t.Errorf("types that may have no account promise some: %+v", g)
	}
	setup := stackPwTestDeploys()[:1]
	setup[0].state = DeployProvisioning
	if g := stackPwTestGroups(t, stackPwTestDesign, setup...)[0]; g.State != stackPwReady || g.Note == "" {
		t.Errorf("a node still being set up: %+v", g)
	}
}

func TestStackNodePasswordsMongo(t *testing.T) {
	design := `{"frames":[{"id":"f","type":"psmdb","label":"shop"}],"nodes":[{"id":"c","type":"psmdb","label":"cfg","frameId":"f","role":"config"},
	 {"id":"s","type":"psmdb","label":"mongos","frameId":"f","role":"mongos"},{"id":"p","type":"mclusteradmin","label":"panel"}]}`
	sec := mongoSecrets{AdminUser: "admin", AdminPassword: "Pw~a", KeyFile: "Pw~key", PMMUser: "pmm", PMMPassword: "Pw~pmm", PBMUser: "pbm", PBMPassword: "Pw~pbm"}
	panel := stackPwDeploy{node: "p", config: mcaConfig{HTTPPort: 18787}, secrets: mcaSecrets{AdminUser: "madmin", AdminPassword: "Pw~m", ReadOnlyUser: "madmin-ro", ReadOnlyPassword: "Pw~r"}}
	g := stackPwTestGroups(t, design, stackPwDeploy{node: "c", secrets: sec}, stackPwDeploy{node: "s", secrets: sec}, panel)
	if len(g) != 1 || !slices.Equal(stackPwUsers(g[0]), []string{"admin"}) {
		t.Fatalf("PMM's, PBM's and the panel's accounts are listed where nothing made them: %+v", g)
	}
	if g[0].NodeIDs[0] != "s" {
		t.Errorf("the router is not the first node: %v", g[0].NodeIDs)
	}
	sec.MCAUser, sec.MCAPassword, sec.MCAReadOnlyUser, sec.MCAReadOnlyPassword, sec.OIDCSamplePassword = "madmin", "Pw~m", "madmin-ro", "Pw~r", "Pw~o"
	cfg := mongoConfig{MonitoredBy: "pmm.example.net", BackupRepo: "PBM", OIDCSampleUsers: mongoOIDCSampleUsers}
	g = stackPwTestGroups(t, design, stackPwDeploy{node: "c", config: cfg, secrets: sec}, stackPwDeploy{node: "s", config: cfg, secrets: sec}, panel)
	if len(g) != 2 || !slices.Equal(stackPwUsers(g[0]), []string{"admin", "madmin", "madmin-ro", "pmm", "pbm", "alice", "bob"}) {
		t.Fatalf("with everything on: %+v", g)
	}
	if x := stackPwFind(t, g[1], "madmin"); x.Link != "http://localhost:18787/" {
		t.Errorf("the panel's link: %q", x.Link)
	}
}

func TestStackNodePasswordsVMHasNoDockerCommand(t *testing.T) {
	g := stackPwTestGroups(t, `{"nodes":[{"id":"p","type":"pg","label":"pg"}]}`,
		stackPwDeploy{node: "p", vm: true, secrets: pgSecrets{SuperUser: "postgres", SuperPassword: "Pw~s"}})
	if x := stackPwFind(t, g[0], "postgres"); x.Command != "" {
		t.Errorf("a VM node's command: %q", x.Command)
	}
}

func TestStackNodePasswordsAllInOne(t *testing.T) {
	t.Setenv("VALKEY_PASSWORD", "Pw~valkey")
	design := `{"nodes":[{"id":"a","type":"aio","label":"box","aioInstances":[{"id":"1","kind":"pxc","name":"pxc01","members":2},
	 {"id":"2","kind":"pg","name":"pg01","rootPassword":"Pw~ignored"},{"id":"3","kind":"valkey","name":"vk01"},{"id":"4","kind":"haproxy","name":"ha01"}]}]}`
	var n designNode
	if n = buildDoc(Stack{Design: []byte(design)}).Nodes[0]; len(n.AIOInstances) != 4 {
		t.Fatalf("the design's instances were not read: %+v", n)
	}
	cfg := aioConfig{Instances: aioPlan(n, "example.net", "box")}
	for i := range cfg.Instances {
		cfg.Instances[i].Ready = true
	}
	// What an older node recorded: the MySQL family's only.
	g := stackPwTestGroups(t, design, stackPwDeploy{node: "a", config: cfg, secrets: stackPwTestMySQL("rec")})
	if len(g) != 3 || g[0].Name != "box / pxc01" || g[0].Kind != "PXC · 2 members" || g[1].Name != "box / pg01" || g[2].Name != "box / vk01" {
		t.Fatalf("groups: %+v", g)
	}
	if x := stackPwFind(t, g[1], "postgres"); x.Password != pgFamilySecrets().SuperPassword || !strings.Contains(x.Use, stackPwFromSettings) {
		t.Errorf("a password that is not recorded says so, and the design's is not used: %+v", x)
	}
	if x := stackPwFind(t, g[2], "default"); x.Password != "Pw~valkey" || !strings.Contains(x.Use, stackPwFromSettings) {
		t.Errorf("a password that is not recorded says so: %+v", x)
	}
	rec := aioFamilySecrets()
	rec.PGSuperPassword, rec.ValkeyPassword = "Pw~recPG", "Pw~recValkey"
	g = stackPwTestGroups(t, design, stackPwDeploy{node: "a", config: cfg, secrets: rec})
	if x := stackPwFind(t, g[1], "postgres"); x.Password != "Pw~recPG" || strings.Contains(x.Use, stackPwFromSettings) {
		t.Errorf("a recorded password: %+v", x)
	}
	if x := stackPwFind(t, g[2], "default"); x.Password != "Pw~recValkey" || strings.Contains(x.Use, stackPwFromSettings) {
		t.Errorf("a recorded password: %+v", x)
	}
	if g := stackPwTestGroups(t, design); len(g) != 1 || g[0].State != stackPwUndeployed {
		t.Errorf("before deploy: %+v", g)
	}
}

func TestStackNodePasswordsHiddenFromGuests(t *testing.T) {
	groups := stackPwTestGroups(t, stackPwTestDesign, stackPwTestDeploys()...)
	var doc any
	json.Unmarshal(mustJSON(map[string]any{"groups": groups}), &doc)
	out := string(mustJSON(scrubJSON(doc, false)))
	if strings.Contains(out, "Pw~") || strings.Contains(out, envOr("PMM_PASSWORD", "pmm_password")) {
		t.Error("a password is still there after the mask")
	}
	for _, want := range []string{"orders", "PXC · 3 nodes", "clustercheck", "mysql -uroot -p", "https://localhost:18443/", secretMask} {
		if !strings.Contains(out, want) {
			t.Errorf("the mask took %q too", want)
		}
	}
}

// ---------------------------------------------------------------- nothing recorded is forgotten

// stackPwCoverage is every struct a deployment's secrets are kept in, with a node type that has it.
var stackPwCoverage = map[string]struct {
	sample   any
	node     string
	config   any
	left     map[string]string // fields that are not listed, and why
	leftType string            // why none of it is
}{
	"aioSecrets": {sample: aioSecrets{}, node: "aio", left: map[string]string{
		"ClusterCheckUser": "aioMySQLBaseline makes no such account", "ClusterCheckPassword": "aioMySQLBaseline makes no such account"}},
	"pxcSecrets":      {sample: pxcSecrets{}, node: "ps", config: map[string]any{"monitoredBy": "pmm.example.net"}},
	"pgSecrets":       {sample: pgSecrets{}, node: "patroni", config: map[string]any{"monitoredBy": "pmm.example.net"}},
	"proxysqlSecrets": {sample: proxysqlSecrets{}, node: "proxysql"},
	"pmmSecrets":      {sample: pmmSecrets{}, node: "pmm"},
	"valkeySecrets":   {sample: valkeySecrets{}, node: "valkey", config: map[string]any{"monitoredBy": "pmm.example.net"}},
	"keycloakSecrets": {sample: keycloakSecrets{}, node: "keycloak"},
	"sambaSecrets":    {sample: sambaSecrets{}, node: "sambaad"},
	"seaweedSecrets":  {sample: seaweedSecrets{}, node: "seaweedfs"},
	"vncSecrets":      {sample: vncSecrets{}, node: "vnc"},
	"cephSecrets":     {sample: cephSecrets{}, node: "ceph"},
	"mcaSecrets":      {sample: mcaSecrets{}, node: "mclusteradmin"},
	"openbaoSecrets":  {sample: openbaoSecrets{}, node: "openbao"},
	"mongoSecrets": {sample: mongoSecrets{}, node: "psm",
		config: map[string]any{"monitoredBy": "pmm.example.net", "backupRepo": "PBM", "oidcSampleUsers": "alice (dbadmins)"},
		left:   map[string]string{"KeyFile": "the members' own key file: nobody signs in with it"}},
	"nodeSecrets": {sample: nodeSecrets{}, node: "intranet", left: map[string]string{
		"Domain": "the mail domain, not a credential", "BaseDN": "the directory's base, not a credential"}},
	"simSecrets":          {leftType: "the account of the database it is linked to, listed there"},
	"pagerPanicSecrets":   {leftType: "DBCanvas calls the game with it; the game's page asks for none"},
	"clusterCadetSecrets": {leftType: "DBCanvas calls the app with it; the app's page asks for none"},
	"k3dSecrets":          {leftType: "a Kubernetes cluster's, listed by stackpasswords_k8s.go"},
}

// stackPwExtraSecrets are the keys added to a node's secrets outside its struct (persistSecretKey).
var stackPwExtraSecrets = map[string]string{
	"oidcSamplePassword":    "listed with the sample Keycloak users",
	"pcsmSourcePassword":    "listed on the Linux Client",
	"pcsmTargetPassword":    "listed on the Linux Client",
	"xbTransitionKeysField": "XtraBackup's keyring transition keys: read by a restore, not signed in with",
}

func TestStackNodePasswordsCoversEverySecret(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source to read: %v", err)
	}
	fset := token.NewFileSet()
	seen, keys := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), "ecrets struct") && !strings.Contains(string(src), "persistSecretKey") {
			continue // parsing every file would take seconds
		}
		tree, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.TypeSpec:
				if _, ok := x.Type.(*ast.StructType); ok && strings.HasSuffix(x.Name.Name, "ecrets") {
					seen[x.Name.Name] = true
				}
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok || len(x.Args) < 3 {
					return true
				}
				switch sel.Sel.Name {
				case "persistSecretKey":
					keys[stackPwKeyOf(x.Args[2])] = true
				case "persistSecretKeys":
					lit, ok := x.Args[2].(*ast.CompositeLit)
					if !ok {
						t.Errorf("%s: persistSecretKeys is given something other than a literal map", f)
						return true
					}
					for _, e := range lit.Elts {
						keys[stackPwKeyOf(e.(*ast.KeyValueExpr).Key)] = true
					}
				}
			}
			return true
		})
	}
	for name := range seen {
		if _, ok := stackPwCoverage[name]; !ok {
			t.Errorf("%s holds a node's secrets, and the Passwords list does not know it: list its accounts in stackpasswords_nodes.go, or say here why not", name)
		}
	}
	for name := range stackPwCoverage {
		if !seen[name] {
			t.Errorf("%s is no longer in the source", name)
		}
	}
	for k := range keys {
		if stackPwExtraSecrets[k] == "" {
			t.Errorf("%q is added to a node's secrets, and the Passwords list does not know it", k)
		}
	}

	for name, c := range stackPwCoverage {
		if c.leftType != "" {
			continue
		}
		v := reflect.New(reflect.TypeOf(c.sample)).Elem()
		if v.Type().Name() != name {
			t.Fatalf("%s is given a %s", name, v.Type().Name())
		}
		want := map[string][]string{}
		for _, f := range reflect.VisibleFields(v.Type()) {
			if f.Anonymous {
				continue // its fields are among these
			}
			to := v.FieldByIndex(f.Index)
			switch f.Type.Kind() {
			case reflect.String:
				want[f.Name] = []string{"V~" + f.Name}
				to.SetString(want[f.Name][0])
			case reflect.Slice:
				want[f.Name] = []string{"V~" + f.Name + "1", "V~" + f.Name + "2"}
				to.Set(reflect.ValueOf(want[f.Name]))
			case reflect.Int:
				to.SetInt(3)
			default:
				t.Fatalf("%s.%s is a %s, which this test cannot fill in", name, f.Name, f.Type)
			}
		}
		read := stackPwReaders[c.node]
		if c.node == "aio" { // an instance of each product, on one node
			read = func(p stackPwNode) (l stackPwList) {
				for _, kind := range []string{"ps", "patroni", "psmdb", "valkey", "proxysql"} {
					l = append(l, stackPwAIOAccounts(p, aioInstanceRuntime{Inst: kind + "01", Kind: kind}, aioInstance{Kind: kind, PMMNodeID: "pm"})...)
				}
				return l
			}
		}
		p := newStackPwNode(designNode{ID: "n", Type: c.node}, Deployment{StackID: 1, NodeID: "n", ContainerID: "c0",
			Config: mustJSON(c.config), Secrets: mustJSON(v.Interface())}, func(string, string) bool { return true })
		var listed []string
		for _, x := range read(p) {
			listed = append(listed, x.User, x.Password)
		}
		for field, values := range want {
			for _, value := range values {
				if in, left := slices.Contains(listed, value), c.left[field] != ""; in == left {
					t.Errorf("%s.%s: listed %v, left out on purpose %v", name, field, in, left)
				}
			}
		}
		for field := range c.left {
			if want[field] == nil {
				t.Errorf("%s has no %s to leave out", name, field)
			}
		}
	}
}

// stackPwKeyOf is a key as it is written: a string's text, or a constant's name.
func stackPwKeyOf(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.BasicLit:
		return strings.Trim(x.Value, `"`)
	case *ast.Ident:
		return x.Name
	}
	return "an expression"
}

// Every type of node the designer has is either listed, or known here to have no account.
func TestStackNodePasswordsKnowsEveryNodeType(t *testing.T) {
	none := []string{"aio", "k3d", "kubeadm", // handled apart
		"haproxy", "pgbouncer", "orchestrator", "repository", // no sign-in of their own, or their backend's
		"stocksim", "perfsim", "pagerpanic", "clustercadet"}
	for typ := range designCatalog().byNode {
		if (stackPwReaders[typ] != nil) == slices.Contains(none, typ) {
			t.Errorf("%s: list its accounts in stackPwReaders, or add it to the types with none", typ)
		}
	}
}
