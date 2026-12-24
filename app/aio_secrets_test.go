package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// aioTestSettings sets the node passwords an All-in-One node is built with.
func aioTestSettings(t *testing.T, mark string) {
	t.Helper()
	for _, k := range []string{"MYSQL_ROOT_PASSWORD", "MYSQL_ADMIN_PASSWORD", "REPL_PASSWORD", "MONITOR_PASSWORD", "CLUSTER_PASSWORD",
		"POSTGRES_PASSWORD", "MONGODB_ADMIN_PASSWORD", "VALKEY_PASSWORD", "PMM_PASSWORD"} {
		t.Setenv(k, mark+"-"+k)
	}
}

func aioTestDeployment(t *testing.T, sec any, ready func(aioInstanceRuntime) bool) (designNode, Deployment, map[string]aioInstanceRuntime) {
	t.Helper()
	n := designNode{ID: "a", Type: "aio", OS: "oraclelinux", AIOInstances: []aioInstance{
		{ID: "1", Kind: "ps", Name: "ps01"}, {ID: "2", Kind: "pg", Name: "pg01"},
		{ID: "3", Kind: "psmdb", Name: "mdb01"}, {ID: "4", Kind: "valkey", Name: "vk01"}, {ID: "5", Kind: "proxysql", Name: "px01"},
	}}
	members := aioPlan(n, "example.net", "box")
	by := map[string]aioInstanceRuntime{}
	for i := range members {
		members[i].Ready = ready(members[i])
		by[members[i].Kind] = members[i]
	}
	return n, Deployment{NodeID: "a", ContainerID: "c1", Config: mustJSON(aioConfig{Instances: members}), Secrets: mustJSON(sec)}, by
}

func aioEverythingReady(aioInstanceRuntime) bool { return true }

// The passwords every reader uses are the ones the node was deployed with, whatever the
// settings say later.
func TestAIOReadersUseTheRecordedPasswords(t *testing.T) {
	aioTestSettings(t, "old")
	_, dep, m := aioTestDeployment(t, aioFamilySecrets(), aioEverythingReady)
	aioTestSettings(t, "new")

	for kind, want := range map[string]string{"ps": "old-MYSQL_ADMIN_PASSWORD", "pg": "old-POSTGRES_PASSWORD", "psmdb": "old-MONGODB_ADMIN_PASSWORD"} {
		if _, _, _, pass := aioInstanceCreds(dep, m[kind]); pass != want {
			t.Errorf("%s signs in with %q, want %q", kind, pass, want)
		}
	}
	for kind, want := range map[string]string{"pg": "old-POSTGRES_PASSWORD", "psmdb": "old-MONGODB_ADMIN_PASSWORD",
		"valkey": "old-VALKEY_PASSWORD", "proxysql": "old-CLUSTER_PASSWORD"} {
		if _, _, pass := aioPMMTarget(dep, m[kind]); pass != want {
			t.Errorf("PMM is given %q for %s, want %q", pass, kind, want)
		}
	}
	if got := aioSecretsOf(dep).pmmAccount(); got != "old-PMM_PASSWORD" {
		t.Errorf("PMM's account: %q", got)
	}
	held := (&App{}).dexHeldOn(dexTarget{Conn: dexConnection{Engine: dexPostgres}}, dep, true)
	if len(held) != 2 || held[0].pass != "old-POSTGRES_PASSWORD" || held[1].pass != "old-REPL_PASSWORD" {
		t.Errorf("Run as holds %+v", held)
	}
}

// A node deployed before the other products' passwords were recorded falls back to the settings.
func TestAIOReadersFallBackForAnOlderNode(t *testing.T) {
	aioTestSettings(t, "now")
	old := mysqlFamilySecrets()
	old.PMMPassword = ""
	_, dep, m := aioTestDeployment(t, old, aioEverythingReady)
	for kind, want := range map[string]string{"ps": "now-MYSQL_ADMIN_PASSWORD", "pg": "now-POSTGRES_PASSWORD", "psmdb": "now-MONGODB_ADMIN_PASSWORD"} {
		if _, _, user, pass := aioInstanceCreds(dep, m[kind]); pass != want || user == "" {
			t.Errorf("%s signs in as %q with %q, want %q", kind, user, pass, want)
		}
	}
	if _, _, pass := aioPMMTarget(dep, m["valkey"]); pass != "now-VALKEY_PASSWORD" {
		t.Errorf("valkey: %q", pass)
	}
	if got := aioSecretsOf(dep).pmmAccount(); got != "now-MONITOR_PASSWORD" {
		t.Errorf("PMM's account was given the monitor account's password there: %q", got)
	}
}

// A deploy that adds an instance to a running node keeps the node's passwords.
func TestAIORedeployKeepsThePasswordsInUse(t *testing.T) {
	aioTestSettings(t, "old")
	first := aioFamilySecrets()
	_, dep, _ := aioTestDeployment(t, first, aioEverythingReady)
	aioTestSettings(t, "new")
	if got := aioKeptSecrets(dep); got != first {
		t.Errorf("the record changed under running instances: %+v", got)
	}

	// An older record: what running instances were given is not known, so it stays unrecorded;
	// a product with none running is recorded, and built with that.
	oldRec := first.pxcSecrets
	_, dep, _ = aioTestDeployment(t, oldRec, func(m aioInstanceRuntime) bool { return m.Kind != "valkey" })
	got := aioKeptSecrets(dep)
	if got.pxcSecrets != oldRec {
		t.Errorf("MySQL's record changed: %+v", got.pxcSecrets)
	}
	if got.PGSuperPassword != "" || got.PGReplPassword != "" || got.MongoAdminPassword != "" {
		t.Errorf("recorded a password running instances may not have: %+v", got)
	}
	if got.ValkeyPassword != "new-VALKEY_PASSWORD" {
		t.Errorf("a product built now is recorded: %q", got.ValkeyPassword)
	}
	if got := aioKeptSecrets(Deployment{}); got != aioFamilySecrets() {
		t.Errorf("a first deploy takes the settings: %+v", got)
	}
}

// Adding an instance leaves the others built: they are listed by the tools and not built again.
func TestAIORedeployKeepsInstancesReady(t *testing.T) {
	n, dep, _ := aioTestDeployment(t, aioFamilySecrets(), aioEverythingReady)
	n.AIOInstances = append(n.AIOInstances, aioInstance{ID: "6", Kind: "ps", Name: "ps02"})
	members := aioPlan(n, "example.net", "box")
	prev := aioPrevInstances(dep)
	aioKeepReady(members, prev)
	for _, m := range members {
		if m.Ready != (m.Inst != "ps02") {
			t.Errorf("%s: ready %v", m.Inst, m.Ready)
		}
	}
	if fresh := aioFreshInstances(prev, members); len(fresh) != 1 || !fresh["ps02"] {
		t.Errorf("to build: %v", fresh)
	}
}

// The secrets keep MySQL's keys, and no key serves two products.
func TestAIOSecretsKeys(t *testing.T) {
	aioTestSettings(t, "x")
	var k map[string]string
	if err := json.Unmarshal(mustJSON(aioFamilySecrets()), &k); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"rootPassword": "x-MYSQL_ROOT_PASSWORD", "adminPassword": "x-MYSQL_ADMIN_PASSWORD",
		"replPassword": "x-REPL_PASSWORD", "pgSuperUser": "postgres", "pgSuperPassword": "x-POSTGRES_PASSWORD", "pgReplPassword": "x-REPL_PASSWORD",
		"mongoAdminPassword": "x-MONGODB_ADMIN_PASSWORD", "valkeyPassword": "x-VALKEY_PASSWORD", "pmmUserPassword": "x-PMM_PASSWORD"} {
		if k[key] != want {
			t.Errorf("%s = %q, want %q", key, k[key], want)
		}
	}
}

// A design from an earlier release may set rootPassword on an instance. It still loads, and the
// value goes nowhere.
func TestAIOIgnoresAnInstanceRootPassword(t *testing.T) {
	design := []byte(`{"nodes":[{"id":"a","type":"aio","label":"box","aioInstances":[
	 {"id":"1","kind":"pg","name":"pg01","rootPassword":"Pw~hidden"},{"id":"2","kind":"valkey","name":"vk01","rootPassword":"Pw~hidden"}]}]}`)
	var doc designDoc
	if err := json.Unmarshal(design, &doc); err != nil || len(doc.Nodes) != 1 || len(doc.Nodes[0].AIOInstances) != 2 {
		t.Fatalf("the design does not load: %v %+v", err, doc)
	}
	if strings.Contains(string(mustJSON(doc)), "Pw~hidden") {
		t.Error("the value was read")
	}
	file, err := encodeStackFile(Stack{Name: "lab", Design: design})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseStackFile(file); err != nil {
		t.Errorf("a stack file with it is refused: %v", err)
	}
	if strings.Contains(string(sanitizeTemplateDesign(design)), "Pw~hidden") {
		t.Error("a template would carry the value")
	}
}

// The provisioners take the passwords from the set that is recorded: one read from the settings
// on the way would differ from it after a setting changed.
func TestAIOProvisionersReadNoPasswordSetting(t *testing.T) {
	re := regexp.MustCompile(`mysqlFamilySecrets\(\)|pgFamilySecrets\(\)|valkeyFamilySecrets\(\)|envOr\("[A-Z_]*PASSWORD"`)
	files, _ := filepath.Glob("aio*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "aio_secrets.go" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if re.MatchString(line) && !strings.HasPrefix(line, "//") && !strings.HasPrefix(line, "func aioMongoAdminPassword()") {
				t.Errorf("%s: %s", f, strings.TrimSpace(line))
			}
		}
	}
}
