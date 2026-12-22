package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestDexMembersReach(t *testing.T) {
	app := newTestApp(t)
	st := membersStack(t, app)
	ctx := context.Background()
	id := func(s string) string { return fmt.Sprintf("%d~%s", st.ID, s) }
	cfg, err := app.dexResolve(ctx, id("n~mc"))
	if err != nil || !cfg.Conn.ReadOnly || cfg.Conn.Role != "config" || cfg.Conn.Caps.EditableRows {
		t.Fatalf("%v %+v", err, cfg.Conn)
	}
	for _, x := range app.dexStackTargets(ctx, st) {
		if x.Conn.Role == "config" {
			t.Error("the tools that write see a config server")
		}
	}
	listed, group := false, dexConnection{}
	for _, c := range app.dexStackConnections(ctx, st) {
		listed = listed || c.NodeID == "mc" && c.Role == "config"
		if c.ID == id("vkc~fs") {
			group = c
		}
	}
	if !listed {
		t.Error("the config server is not listed")
	}
	if group.Kind != dexSentinelKind || !strings.Contains(group.Label, "through Sentinel") || strings.Contains(group.Label, "cluster") {
		t.Errorf("the Sentinel group: %+v", group)
	}

	// The account of a shard's member is the one made on the shard, once it is known.
	dep, _ := app.store.GetDeployment(st.ID, "m1")
	dep.Secrets, _ = json.Marshal(mongoSecrets{AdminUser: "admin", AdminPassword: "s3cret", MCAUser: "panel", MCAPassword: "p1", PMMUser: "pmm", PMMPassword: "p2"})
	if err := app.store.UpsertDeployment(dep); err != nil {
		t.Fatal(err)
	}
	m1, _ := app.dexResolve(ctx, id("n~m1"))
	var names []string
	for _, h := range dexShardAccounts(m1, dexHeldFrom(dexMongoDB, dep.Secrets)) {
		names = append(names, h.Name)
	}
	if strings.Join(names, " ") != "admin pmm panel" {
		t.Errorf("the order to try: %v", names)
	}
	dexShardAs.Store(dep.ContainerID, "pmm")
	t.Cleanup(func() { dexShardAs.Delete(dep.ContainerID) })
	m1, _ = app.dexResolve(ctx, id("n~m1"))
	if m1.User != "pmm" || m1.Pass != "p2" || !strings.Contains(m1.Conn.Note, "writes nothing") {
		t.Errorf("%s %q", m1.User, m1.Conn.Note)
	}
	if router, _ := app.dexResolve(ctx, id("n~m0")); router.User != "admin" {
		t.Errorf("mongos is opened as %s", router.User)
	}
}

func TestDexPickPrimary(t *testing.T) {
	ms := []dexGroupServer{{node: "a", fqdn: "vk-1.example.net"}, {node: "b", fqdn: "vk-2.example.net"}, {node: "c", fqdn: "vk-3.example.net"}}
	str := func(s string) dexRESPValue { return dexRESPValue{Kind: dexRESPString, Str: s} }
	primary, sentinels := "vk-1.example.net", true
	ask := func(m dexGroupServer, port int, cmd ...string) (dexRESPValue, bool) {
		if m.node == "a" && primary != "vk-1.example.net" {
			return dexRESPValue{}, false // the old primary is down
		}
		if port == valkeySentinelPort {
			return dexRESPValue{Items: []dexRESPValue{str(primary), str("6379")}}, sentinels && cmd[2] == "sent"
		}
		role := "slave"
		if m.fqdn == primary || m.node == "c" && primary == "10.0.0.3" {
			role = "master"
		}
		return dexRESPValue{Items: []dexRESPValue{str(role)}}, true
	}
	addr := func(m dexGroupServer) string {
		return map[string]string{"a": "10.0.0.1:6379", "b": "10.0.0.2:6379", "c": "10.0.0.3:6379"}[m.node]
	}
	for _, c := range []struct {
		at, want  string
		sentinels bool
	}{{"vk-1.example.net", "a", true}, {"vk-2.example.net", "b", true}, {"10.0.0.3", "c", true}, {"vk-3.example.net", "c", false}} {
		primary, sentinels = c.at, c.sentinels
		if m, ok := dexPickPrimary(ms, "sent", ask, addr); !ok || m.node != c.want {
			t.Errorf("%+v: %+v", c, m)
		}
	}
}

func TestDexLinks(t *testing.T) {
	doc := designDoc{Frames: []designFrame{{ID: "f1", Label: "one"}, {ID: "f2", Label: "two"}},
		Nodes: []designNode{{ID: "a", Label: "a", FrameID: "f1"}, {ID: "b", Label: "b", FrameID: "f2"}, {ID: "s", Label: "src"}, {ID: "r1", Label: "rep1"}, {ID: "r2", Label: "rep2"}, {ID: "x", Label: "x"}},
		Edges: []designEdge{{Type: "async", From: edgeEnd{Node: "a"}, To: edgeEnd{Node: "b"}}, {Type: "async", From: edgeEnd{Node: "s"}, To: edgeEnd{Node: "r1"}},
			{Type: "bidir", From: edgeEnd{Node: "r1"}, To: edgeEnd{Node: "r2"}}, {Type: "directional", From: edgeEnd{Node: "s"}, To: edgeEnd{Node: "x"}}}}
	if j := dexLinks(doc, "f1"); len(j) != 1 || j["f2"] != "replicates from a" {
		t.Errorf("%v", j)
	}
	if j := dexLinks(doc, "f2"); j["f1"] != "the source of b" {
		t.Errorf("%v", j)
	}
	if j := dexLinks(doc, "r2"); len(j) != 2 || j["s"] != "the source of rep1" || !strings.Contains(j["r1"], "both ways") {
		t.Errorf("%v", j)
	}
	if j := dexLinks(doc, "x"); len(j) != 0 {
		t.Errorf("a line that is not replication joined %v", j)
	}
}

func TestDexPodMembers(t *testing.T) {
	var list struct{ Items []dexPod }
	err := json.Unmarshal([]byte(`{"items":[
	 {"metadata":{"name":"my-cfg-0","labels":{"app.kubernetes.io/instance":"my","app.kubernetes.io/component":"cfg","app.kubernetes.io/replset":"cfg"}},"status":{"podIP":"10.42.0.9","conditions":[{"type":"Ready","status":"True"}]}},
	 {"metadata":{"name":"my-mongos-0","labels":{"app.kubernetes.io/instance":"my","app.kubernetes.io/component":"mongos"}},"status":{"podIP":"10.42.0.8","conditions":[{"type":"Ready","status":"True"}]}},
	 {"metadata":{"name":"my-rs0-0","labels":{"app.kubernetes.io/instance":"my","app.kubernetes.io/component":"mongod","app.kubernetes.io/replset":"rs0"}},"status":{"podIP":"10.42.0.7","conditions":[{"type":"Ready","status":"True"}]}},
	 {"metadata":{"name":"my-rs0-1","labels":{"app.kubernetes.io/instance":"my","app.kubernetes.io/component":"mongod","app.kubernetes.io/replset":"rs0"}},"status":{"conditions":[{"type":"Ready","status":"False"}]}},
	 {"metadata":{"name":"other-rs0-0","labels":{"app.kubernetes.io/instance":"other","app.kubernetes.io/component":"mongod"}}}]}`), &list)
	if err != nil {
		t.Fatal(err)
	}
	c := dexCluster{Engine: dexMongoDB}
	dexPodMembers(&c, 7, k8sEndpoint{Engine: dexMongoDB, CRName: "my", FrameID: "fk", Operator: "psmdb"}, list.Items)
	if memberLabels(c) != "my-cfg-0/cfg my-mongos-0* my-rs0-0/rs0" || !c.Sharded || !c.Members[0].Config || len(c.Absent) != 1 {
		t.Errorf("%s %+v", memberLabels(c), c)
	}
	if ref, err := dexParseID(c.Members[2].ID); err != nil || ref.Extra != "pod.my-rs0-0" {
		t.Errorf("%+v %v", ref, err)
	}
	for _, x := range []struct {
		engine string
		l      map[string]string
		want   string
	}{
		{dexPostgres, map[string]string{"cnpg.io/cluster": "c", "cnpg.io/podRole": "instance"}, "member"},
		{dexPostgres, map[string]string{"cnpg.io/cluster": "c", "cnpg.io/podRole": "pooler"}, ""},
		{dexPostgres, map[string]string{"postgres-operator.crunchydata.com/cluster": "c", "postgres-operator.crunchydata.com/data": "postgres", "postgres-operator.crunchydata.com/instance": "i"}, "member"},
		{dexMySQL, map[string]string{"app.kubernetes.io/instance": "c", "app.kubernetes.io/component": "pxc"}, "member"},
		{dexMySQL, map[string]string{"app.kubernetes.io/instance": "c", "app.kubernetes.io/component": "haproxy"}, ""},
	} {
		if role, _ := dexPodRole(x.engine, "c", x.l); role != x.want {
			t.Errorf("%v: %q", x.l, role)
		}
	}
}

// ---------------------------------------------------------------- configuration files

func dexRunConfScript(t *testing.T, style string, files ...string) dexConfText {
	t.Helper()
	cmd := exec.Command("sh", "-c", dexConfScript)
	cmd.Env = append(os.Environ(), "STYLE="+style, "FILES="+strings.Join(files, " "))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return dexParseConfText(string(out))
}

func TestDexMyConf(t *testing.T) {
	d := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(d, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	main := write("my.cnf", "[client]\npassword=hidden\n[mysqld]\nmax-connections = 500 # why\nskip-log-bin\nskip_name_resolve\ninnodb_buffer_pool_size=1G\nloose-innodb_file_per_table\n!includedir "+d+"/conf.d\nport=3306\n[mysqldump]\nmax_allowed_packet=1\n")
	write("conf.d/a.cnf", "[mysqld]\nmax_connections=600\nsql_mode='ANSI_QUOTES,NO_ZERO_DATE'\nwsrep_provider_options=\"gcache.size=1G; gcs.fc_limit=64\"\n")
	write("conf.d/b.cnf", "[mysqld-9.9]\nmax_connections=1\n[mysqld-8.0]\nlog-slave-updates\n")
	write("conf.d/c.txt", "[mysqld]\nmax_connections=2\n")
	auto := write("mysqld-auto.cnf", `{"Version": 2, "mysql_dynamic_variables": {"long_query_time": {"Value": "2.000000", "Metadata": {}}}, "mysql_static_variables": {"back_log": {"Value": "77", "Metadata": {}}}}`)
	live := map[string]string{"version": "8.0.36", "max_connections": "600", "log_bin": "OFF", "skip_name_resolve": "ON", "innodb_buffer_pool_size": "1073741824", "innodb_file_per_table": "ON",
		"sql_mode": "NO_ZERO_DATE,ANSI_QUOTES", "port": "3306", "log_replica_updates": "ON", "long_query_time": "2.000000", "back_log": "80", "max_allowed_packet": "67108864",
		"wsrep_provider_options: gcache.size": "1G", "wsrep_provider_options: gcs.fc_limit": "100"}
	c := dexRunConfScript(t, "mysql", main, filepath.Join(d, "none.cnf"), auto)
	if len(c.files) != 4 || c.now == 0 {
		t.Fatalf("%+v", c.files)
	}
	conf := dexMyConf(c, live)
	bad := []string{}
	for name, v := range live {
		if f, ok := conf[name]; ok && !dexMySame(name, f.val, v) {
			bad = append(bad, name+"="+f.val)
		}
	}
	slices.Sort(bad)
	if strings.Join(bad, " ") != "back_log=77 wsrep_provider_options: gcs.fc_limit=64" {
		t.Errorf("not as in the file: %v", bad)
	}
	for _, name := range []string{"max_connections", "log_bin", "skip_name_resolve", "innodb_file_per_table", "log_replica_updates", "sql_mode", "long_query_time"} {
		if _, ok := conf[name]; !ok {
			t.Errorf("%s was not read", name)
		}
	}
	if _, ok := conf["max_allowed_packet"]; ok {
		t.Error("another program's section was read")
	}
	// 8.0's first form of the file.
	if p := dexMyPersisted(`{"Version": 1, "mysql_server": {"max_connections": {"Value": "9"}, "mysql_server_static_options": {"back_log": {"Value": "3"}}}}`); p["max_connections"] != "9" || p["back_log"] != "3" {
		t.Errorf("%v", p)
	}
	if n, _, _ := dexMyName("wsrep_slave_threads", map[string]string{"wsrep_applier_threads": "1"}); n != "wsrep_applier_threads" {
		t.Error(n)
	}
	if !dexMySame("log_error", "error.log", "/var/lib/mysql/error.log") || !dexMySame("datadir", "/var/lib/mysql", "/var/lib/mysql/") || dexMySame("innodb_flush_log_at_trx_commit", "2", "1") {
		t.Error("paths and numbers")
	}
	if !dexMySame("optimizer_switch", "mrr=off", "index_merge=on,mrr=off") || dexMySame("optimizer_switch", "mrr=on", "mrr=off") {
		t.Error("switches")
	}
}

func TestDexConfNote(t *testing.T) {
	f := dexConfVal{val: "500", at: 200}
	for _, c := range []struct {
		inFile, same, dynamic, known bool
		started                      int64
		want                         string
	}{
		{false, false, true, true, 100, "set while running and not in the file"},
		{true, false, true, true, 100, "set while running: the file has 500"},
		{true, true, true, true, 100, ""},
		{true, false, false, true, 100, "changed and not restarted: the file has 500"},
		{true, false, false, true, 300, "the file has 500, and the server took this value when it started"},
		{true, false, false, false, 300, "the file has 500: set while running, or adjusted"},
		{false, false, false, true, 100, ""},
	} {
		if n := dexConfNote("max_connections", "1", f, c.inFile, c.same, c.dynamic, c.known, c.started); !strings.HasPrefix(n, c.want) || c.want == "" && n != "" {
			t.Errorf("%+v: %q", c, n)
		}
	}
	if n := dexFileHas("wsrep_sst_auth", "user:hunter2"); strings.Contains(n, "hunter2") {
		t.Error(n)
	}
	if n := dexFileHas("primary_conninfo", "host=a password=hunter2"); strings.Contains(n, "hunter2") {
		t.Error(n)
	}
}

func TestDexVKAndMongoConf(t *testing.T) {
	d := t.TempDir()
	inc := filepath.Join(d, "more.conf")
	main := filepath.Join(d, "valkey.conf")
	_ = os.WriteFile(inc, []byte("maxmemory 100mb\n"), 0o644)
	_ = os.WriteFile(main, []byte("# a comment\nport 6379\nrequirepass \"s3 cret\"\nsave 900 1\nsave 300 10\ninclude "+inc+"\nuser default on\n"), 0o644)
	conf := dexVKConf(dexRunConfScript(t, "valkey", main))
	if conf["save"].val != "900 1 300 10" || conf["requirepass"].val != "s3 cret" || !dexVKSame(conf["maxmemory"].val, "104857600") || conf["user"].val != "" {
		t.Errorf("%+v", conf)
	}
	facts := []dexFact{{Group: "Started with", Name: "config", Val: "/etc/mongod.conf"}, {Group: "Started with", Name: "net.port", Val: "27017"}, {Group: "Started with", Name: "storage.wiredTiger.engineConfig.cacheSizeGB", Val: "1"},
		{Group: "Parameters", Name: "logLevel", Val: "2"}, {Group: "Parameters", Name: "transactionLifetimeLimitSeconds", Val: "90"}, {Group: "Parameters", Name: "profiler slowms", Val: "100"}}
	notes := map[string]string{}
	dexMongoNotes(map[string]dexConfVal{"net.port": {val: "27017"}, "storage.wiredTiger.engineConfig.cacheSizeGB": {val: "2"}, "setParameter.transactionLifetimeLimitSeconds": {val: "60"}, "security.authorization": {val: "enabled"}}, facts, notes)
	want := map[string]string{"storage.wiredTiger.engineConfig.cacheSizeGB": "changed and not restarted: the file has 2", "transactionLifetimeLimitSeconds": "set while running: the file has 60",
		"logLevel": "set while running and not in the file", "config": "changed and not restarted: the file also has"}
	for k, v := range want {
		if !strings.HasPrefix(notes[k], v) {
			t.Errorf("%s: %q", k, notes[k])
		}
	}
	if len(notes) != len(want) {
		t.Errorf("%v", notes)
	}
	// bindIpAll is an address to mongod, not a setting of its own.
	notes = map[string]string{}
	dexMongoNotes(map[string]dexConfVal{"net.bindIpAll": {val: "true"}}, []dexFact{{Group: "Started with", Name: "net.bindIp", Val: "*"}}, notes)
	if len(notes) != 0 {
		t.Errorf("%v", notes)
	}
}

func TestDexPGFileNote(t *testing.T) {
	v := func(s string) *string { return &s }
	for _, c := range []struct {
		file                        *string
		live, unit, source, problem string
		pending                     bool
		context, want               string
	}{
		{v("128MB"), "16384", "8kB", "configuration file", "", false, "postmaster", ""},
		{v("on"), "on", "", "configuration file", "", false, "sighup", ""},
		{v("5min"), "300", "s", "configuration file", "", false, "sighup", ""},
		{v("256MB"), "16384", "8kB", "configuration file", "setting could not be applied", true, "postmaster", "changed and not restarted: the file has 256MB"},
		{v("64MB"), "4096", "kB", "configuration file", "", false, "user", "changed and not loaded: the file has 64MB"},
		{v("100"), "200", "", "command line", "", false, "postmaster", "given when the server was started"},
		{v("7MB"), "4096", "kB", "default", "", false, "user", "changed and not loaded: the file has 7MB"}, // it was not in the file before
		{v("7"), "100", "", "default", "", false, "postmaster", "changed and not restarted: the file has 7"},
		{v("7MB"), "4096", "kB", "session", "", false, "user", ""},
		{nil, "200", "", "configuration file", "", false, "user", "no longer in the file"},
		{nil, "200", "", "command line", "", false, "user", ""},
	} {
		if n := dexPGFileNote("x", c.file, c.live, c.unit, c.source, c.problem, c.pending, c.context); !strings.HasPrefix(n, c.want) || c.want == "" && n != "" {
			t.Errorf("%+v: %q", c, n)
		}
	}
}

// ---------------------------------------------------------------- rules

func TestDexGTIDAndRules(t *testing.T) {
	u, w := "3e11fa47-71ca-11e1-9e33-c80aa9429562", "4e11fa47-71ca-11e1-9e33-c80aa9429562"
	set := dexGTIDs(strings.ToUpper(u) + ":1-10:15,\n" + u + ":tag:1-3," + w + ":7")
	if dexGTIDCount(set[u], nil) != 11 || dexGTIDCount(set[u+":tag"], nil) != 3 || dexGTIDCount(set[u], []dexGTIDRange{{5, 20}}) != 4 {
		t.Errorf("%v", set)
	}
	state := func(role string, writer bool, facts ...string) dexMemberState {
		s := dexMemberState{Role: role, Writer: writer, v: map[string]string{}}
		for i := 0; i+1 < len(facts); i += 2 {
			s.add("g", facts[i], facts[i+1])
		}
		return s
	}
	src, rep := state("source", true, "read_only", "OFF", "GTIDs executed", w+":1-9"), state("replica", false, "read_only", "ON", "GTIDs executed", w+":1-9,"+u+":1-2", "seconds behind (ch1)", "30", "applier workers", "1")
	src.v["server_uuid"], rep.v["server_uuid"] = w, u
	c := dexCluster{Engine: dexMySQL, Kind: "mysql", Members: []dexMember{{Label: "a"}, {Label: "b"}}}
	r := dexReadings(c, []dexMemberState{src, rep}, []bool{true, true})
	if len(r) != 2 || r[0].Row != "seconds behind (ch1)" || !slices.Contains(r[0].With, "applier workers") || !strings.Contains(r[1].Text, "b holds 2 of its own that a does not have") {
		t.Errorf("%+v", r)
	}
	pg := dexCluster{Engine: dexPostgres, Members: []dexMember{{Label: "a"}, {Label: "b"}}}
	r = dexReadings(pg, []dexMemberState{state("primary", true, "in recovery", "no", "synchronous_standby_names", "*", "sends to", "b (streaming, async)", "slots (unused)", "2 (1)", "Patroni role", "primary"),
		state("replica", false, "in recovery", "yes", "Patroni role", "replica", "Patroni wants a restart", "yes")}, []bool{true, true})
	if len(r) != 3 {
		t.Errorf("%+v", r)
	}
	vk := dexCluster{Engine: dexValkey, Members: []dexMember{{Label: "a"}, {Label: "b"}}}
	s1, s2 := state("primary", true), state("replica", false)
	dexSentinelFacts(map[string]string{"ip": "a", "port": "6379", "flags": "master,s_down", "num-other-sentinels": "0", "quorum": "2", "num-slaves": "1"}, &s1)
	dexSentinelFacts(map[string]string{"ip": "b", "port": "6379", "flags": "master", "num-other-sentinels": "2", "quorum": "2", "num-slaves": "1"}, &s2)
	r = dexReadings(vk, []dexMemberState{s1, s2}, []bool{true, true})
	if len(r) != 3 || !strings.Contains(r[2].Text, "do not name the same primary") {
		t.Errorf("%+v", r)
	}
	if x := dexSettingReading(c, dexRow{Name: "sql_mode", Differs: true}); x == "" {
		t.Error("no reading for sql_mode")
	}
	if x := dexSettingReading(c, dexRow{Name: "sql_mode"}); x != "" {
		t.Error("a reading for a setting that is the same")
	}
	st := state("replica", false)
	dexPatroniFacts(map[string]any{"state": "running", "role": "standby_leader", "timeline": 3.0, "pending_restart": true}, &st)
	if st.Role != "standby leader" || st.v["Patroni wants a restart"] != "yes" || st.v["Patroni timeline"] != "3" {
		t.Errorf("%+v", st)
	}
}

// ---------------------------------------------------------------- proxies

func TestDexProxyUsers(t *testing.T) {
	l := dexProxySQLUsers([][]string{
		{"kept", "app", "app_pw", "10", "1"}, {"live", "app", "*HASH", "10", "1"}, {"live", "app", "*HASH", "10", "1"},
		{"kept", "new", "x", "10", "1"}, {"kept", "off", "x", "30", "0"}, {"live", "off", "x", "30", "0"},
		{"group", "10", "3"}, {"var", "mysql-monitor_username", "mon"}, {"var", "mysql-monitor_password", "m"}}, "mysql")
	if len(l.users) != 4 || l.users[0].secret != "app_pw" || len(l.users[0].problems) != 0 {
		t.Fatalf("%+v", l)
	}
	if n, _ := l.find("new"); !strings.Contains(strings.Join(n.problems, " "), "LOAD MYSQL USERS") {
		t.Errorf("%+v", n)
	}
	if n, _ := dexProxySQLUsers([][]string{{"kept", "new", "x", "0", "1"}}, "pgsql").find("new"); !strings.Contains(strings.Join(n.problems, " "), "LOAD PGSQL USERS TO RUNTIME") {
		t.Errorf("%+v", n)
	}
	if n, _ := l.find("off"); len(n.problems) != 2 {
		t.Errorf("%+v", n)
	}
	b := dexPgBouncerUsers("##CONF\tscram-sha-256\tSELECT usename, passwd FROM pg_shadow WHERE usename = $1\n##FILE\n\"postgres\" \"p\"\"w\"\n;\"old\" \"x\"\n\n##USERS\npostgres\t\napp\ttransaction\npgbouncer\t\n")
	if len(b.users) != 2 || b.users[0].secret != `p"w` || !b.looksUp || b.users[1].says != "looked up on the server" {
		t.Errorf("%+v", b)
	}

	app := sha1Native("app_pw")
	l.addr = "10.0.0.9"
	rows := dexProxyTable(dexMySQL, []dexProxy{{label: "psq"}}, []dexProxyList{l}, []*dexError{nil}, []dexMember{{Label: "s1"}, {Label: "s2"}}, [][]dexServerAccount{
		{{name: "app", host: "%", plugin: "mysql_native_password", secret: app, login: true}, {name: "root", host: "localhost", login: true}, {name: "mon", host: "10.1.%", secret: sha1Native("m"), login: true}},
		{{name: "app", host: "%", plugin: "mysql_native_password", secret: sha1Native("other"), login: true}},
	})
	by := map[string]dexRow{}
	for _, r := range rows {
		by[r.Name] = r
	}
	if r := by["app"]; !r.Differs || r.Notes[1] != "" || !strings.Contains(r.Notes[2], "another password than psq") || !slices.Equal(r.Odd, []int{2}) {
		t.Errorf("%+v", r)
	}
	if r := by["mon"]; !strings.Contains(r.Notes[1], "lets in psq (10.0.0.9)") || !strings.Contains(r.Notes[2], "not on this server") {
		t.Errorf("%+v", r)
	}
	if r := by["root"]; r.Expected == "" || len(r.Notes) != 0 {
		t.Errorf("%+v", r)
	}
	out, _ := json.Marshal(rows)
	for _, s := range []string{"app_pw", app, "*HASH"} {
		if strings.Contains(string(out), s) {
			t.Errorf("a password left: %s", s)
		}
	}
	if !dexHostAdmits("10.0.%", "10.0.0.9", "") || dexHostAdmits("10.1.%", "10.0.0.9", "") || !dexHostAdmits("%", "x", "") {
		t.Error("hosts")
	}
}

func sha1Native(p string) string {
	one := sha1.Sum([]byte(p))
	two := sha1.Sum(one[:])
	return "*" + strings.ToUpper(hex.EncodeToString(two[:]))
}

func TestDexProxyRoute(t *testing.T) {
	rows := [][]string{
		{"digest", "20", "100", "4", "SELECT * FROM orders WHERE id IN (?,?,...) AND name = ?"}, {"digest", "10", "90", "1", "SELECT * FROM orders WHERE id IN (?,?,...) AND name = ?"},
		{"digest", "10", "100", "1", "SELECT * FROM orders WHERE id = ? FOR UPDATE"},
		{"rule", "100", "", "", "0", "^SELECT.*FOR UPDATE", "", "0", "CASELESS", "10", "1", ""}, {"rule", "200", "", "", "0", "^SELECT", "", "0", "CASELESS", "20", "1", ""},
		{"rule", "50", "other", "", "0", ".", "", "0", "", "99", "1", ""},
		{"server", "20", "ps-2.example.net", "3306"}, {"server", "10", "ps-1.example.net", "3306"}}
	r, ok := dexReadProxyRoute(rows, "app", "d", "select * from orders where id in (1, 2, 3) and name = 'a -- b' /* dbcanvas-dex-1 */")
	if !ok || r.Hostgroup != "20" || r.Rule != "200" || len(r.Servers) != 1 {
		t.Errorf("%+v %v", r, ok)
	}
	if r, ok := dexReadProxyRoute(rows, "app", "d", "SELECT * FROM orders WHERE id = 5 FOR UPDATE"); !ok || r.Hostgroup != "10" || r.Rule != "100" {
		t.Errorf("%+v", r)
	}
	if _, ok := dexReadProxyRoute(rows, "app", "d", "SELECT 1"); ok {
		t.Error("a statement ProxySQL did not see has a route")
	}
	w := dexWho{Server: "ps-1:3306", Guess: true, How: "x"}
	(&App{}).dexWhoRouted(context.Background(), nil, &w, dexProxyRoute{Hostgroup: "20", Rule: "200", Text: "^SELECT", Servers: []string{"ps-2:3306"}}, false)
	if w.Server != "ps-2:3306" || w.Guess || !strings.Contains(w.How, "by rule 200") {
		t.Errorf("%+v", w)
	}
	w = dexWho{Server: "ps-1:3306", Guess: true}
	(&App{}).dexWhoRouted(context.Background(), nil, &w, dexProxyRoute{Hostgroup: "20", Servers: []string{"ps-2:3306", "ps-3:3306"}}, false)
	if !strings.Contains(w.Label, "hostgroup 20") {
		t.Errorf("a server outside the hostgroup is still named: %+v", w)
	}
}

func TestDexSamePasswordLive(t *testing.T) {
	const pw = "membersPw-éx"
	t.Run("mysql", func(t *testing.T) {
		a, tg := dexLive(t, dexMySQL)
		ctx := context.Background()
		ad, err := a.dexOpen(ctx, tg)
		if err != nil {
			t.Fatal(err)
		}
		defer ad.Close()
		sql := func(q string) {
			t.Helper()
			if _, _, err := dexReadText(ctx, ad, "", q); err != nil {
				t.Fatal(err)
			}
		}
		drop := func() { sql("DROP USER IF EXISTS members_a@'%', members_b@'%'") }
		drop()
		defer drop()
		sql("CREATE USER members_a@'%' IDENTIFIED WITH caching_sha2_password BY '" + pw + "', members_b@'%' IDENTIFIED WITH mysql_native_password BY '" + pw + "'")
		got, err := dexServerAccounts(ctx, ad, dexMySQL)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, x := range got {
			if !strings.HasPrefix(x.name, "members_") {
				continue
			}
			n++
			if v := dexSamePassword(dexMySQL, x.name, pw, x.plugin, x.secret); v != dexPwSame {
				t.Errorf("%s: %q for the right password", x.plugin, v)
			}
			if v := dexSamePassword(dexMySQL, x.name, pw+"x", x.plugin, x.secret); v != dexPwOther {
				t.Errorf("%s: %q for a wrong password", x.plugin, v)
			}
		}
		if n != 2 {
			t.Errorf("%d accounts", n)
		}
	})
	t.Run("postgres", func(t *testing.T) {
		a, tg := dexLive(t, dexPostgres)
		ctx := context.Background()
		ad, err := a.dexOpen(ctx, tg)
		if err != nil {
			t.Fatal(err)
		}
		defer ad.Close()
		sql := func(q string) {
			t.Helper()
			if _, _, err := dexReadText(ctx, ad, "", q); err != nil {
				t.Fatal(err)
			}
		}
		drop := func() { sql("DROP ROLE IF EXISTS members_a") }
		drop()
		defer drop()
		sql("CREATE ROLE members_a LOGIN PASSWORD '" + strings.ReplaceAll(pw, "é", "e") + "'")
		got, err := dexServerAccounts(ctx, ad, dexPostgres)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(got, func(x dexServerAccount) bool { return x.name == "members_a" })
		if i < 0 {
			t.Fatal("not read")
		}
		if v := dexSamePassword(dexPostgres, "members_a", strings.ReplaceAll(pw, "é", "e"), "", got[i].secret); v != dexPwSame {
			t.Errorf("%q", v)
		}
		if v := dexSamePassword(dexPostgres, "members_a", "nope", "", got[i].secret); v != dexPwOther {
			t.Errorf("%q", v)
		}
		notes := map[string]string{}
		if files, err := dexPGFileNotes(ctx, ad, notes); err != nil || len(files) == 0 {
			t.Errorf("%v %v", files, err)
		}
	})
}

// ---------------------------------------------------------------- one position, documents, keys

func TestDexMembersOnePositionLive(t *testing.T) {
	app, st := membersLive(t, dexPostgres)
	ctx := context.Background()
	tg, err := app.dexResolve(ctx, fmt.Sprintf("%d~n~p1", st.ID))
	if err != nil {
		t.Fatal(err)
	}
	ad, err := app.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	sql := func(db, q string) error { _, _, err := dexReadText(ctx, ad, db, q); return err }
	_ = sql("", "DROP DATABASE IF EXISTS members_pos WITH (FORCE)")
	if err := sql("", "CREATE DATABASE members_pos"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sql("", "DROP DATABASE IF EXISTS members_pos WITH (FORCE)") })
	if err := sql("members_pos", "CREATE TABLE t (id int PRIMARY KEY, n int)"); err != nil {
		t.Fatal(err)
	}
	if err := sql("members_pos", "INSERT INTO t SELECT i, 0 FROM generate_series(1, 5000) i"); err != nil {
		t.Fatal(err)
	}
	// A writer that never stops: without one position every range would differ.
	wctx, stop := context.WithCancel(ctx)
	done := make(chan bool)
	go func() {
		defer close(done)
		w, err := app.dexOpen(ctx, tg)
		if err != nil {
			return
		}
		defer w.Close()
		for i := 0; wctx.Err() == nil; i++ {
			_, _, _ = dexReadText(ctx, w, "members_pos", fmt.Sprintf("UPDATE t SET n = n + 1 WHERE id = %d", i%5000+1))
			time.Sleep(15 * time.Millisecond)
		}
	}()
	c := app.dexClusterOf(ctx, tg)
	out, err := app.dexCompareData(ctx, c, dexObjectRef{Database: "members_pos", Schema: "public", Name: "t"}, 30)
	ct := app.dexCompareCounts(ctx, c, "members_pos", nil, true)
	stop()
	<-done
	if err != nil || out.Differ != 0 || out.Read != 5000 {
		t.Fatalf("%v %+v", err, out)
	}
	if !strings.Contains(out.Note, "one position") {
		t.Logf("no single position was found under this server's load: %s", out.Note)
	}
	if len(ct.Rows) != 1 || ct.Rows[0].Differs || dexText(ct.Rows[0].Cells[0]) != "5000" {
		t.Errorf("%+v", ct)
	}
	t.Log(out.Note, "|", ct.Note)
}

func TestDexDocDiff(t *testing.T) {
	raw := func(d bson.D) bson.Raw {
		b, err := bson.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	a := []bson.Raw{raw(bson.D{{Key: "_id", Value: 1}, {Key: "x", Value: "a"}}), raw(bson.D{{Key: "_id", Value: 2}, {Key: "x", Value: 1}, {Key: "y", Value: 2}}), raw(bson.D{{Key: "_id", Value: "z"}})}
	b := []bson.Raw{raw(bson.D{{Key: "_id", Value: 1}, {Key: "x", Value: "b"}}), raw(bson.D{{Key: "_id", Value: 2}, {Key: "y", Value: 2}, {Key: "x", Value: 1}})}
	rows := dexDocDiff([][]bson.Raw{a, b}, []bool{true, true}, 5)
	if len(rows) != 3 || rows[0].Sub != "x" || dexText(rows[0].Cells[1]) != `"b"` || !strings.Contains(rows[1].Sub, "another order") || rows[2].Cells[1] != nil {
		b, _ := json.Marshal(rows)
		t.Errorf("%s", b)
	}
	if n := dexDocDiff([][]bson.Raw{a, a}, []bool{true, true}, 5); len(n) != 0 {
		t.Errorf("%+v", n)
	}
	cmd := dexDocFind("c", 5, 9, 0, primitive.Timestamp{T: 7, I: 1})
	b2, _ := bson.MarshalExtJSON(cmd, false, false)
	for _, w := range []string{`"min":{"_id":5}`, `"max":{"_id":9}`, `"hint":{"_id":1}`, `"atClusterTime":{"$timestamp":{"t":7,"i":1}}`} {
		if !strings.Contains(string(b2), w) {
			t.Errorf("%s: %s", w, b2)
		}
	}
}

func TestDexCompareKeyLive(t *testing.T) {
	app, st := membersLive(t, dexValkey)
	ctx := context.Background()
	tg, err := app.dexResolve(ctx, fmt.Sprintf("%d~n~s1", st.ID))
	if err != nil {
		t.Fatal(err)
	}
	ad, err := app.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	do := func(cmd string) {
		t.Helper()
		if _, _, err := dexReadText(ctx, ad, "0", cmd); err != nil {
			t.Fatal(cmd, err)
		}
	}
	keys := []string{"members:s", "members:h", "members:z", "members:l", "members:x", "members:set"}
	defer func() { do("DEL " + strings.Join(keys, " ")) }()
	for _, c := range []string{"SET members:s v EX 100", "HSET members:h a 1 b 2", "ZADD members:z 1 a", "RPUSH members:l a b", "XADD members:x * f v", "SADD members:set a b"} {
		do(c)
	}
	c := app.dexClusterOf(ctx, tg)
	for _, k := range keys {
		x, err := app.dexCompareKey(ctx, c, "0", k)
		if err != nil || len(x.Rows) < 3 || slices.ContainsFunc(x.Rows, func(r dexRow) bool { return r.Differs }) {
			t.Errorf("%s: %v %+v", k, err, x.Rows)
		}
	}
	if _, err := app.dexCompareKey(ctx, c, "0", "members:none"); err == nil {
		t.Error("a key that is nowhere")
	}
	s := func(xs ...string) (v dexRESPValue) {
		for _, x := range xs {
			v.Items = append(v.Items, dexRESPValue{Kind: dexRESPString, Str: x})
		}
		return v
	}
	if dexKeyHash("hash", s("a", "1", "b", "2")) != dexKeyHash("hash", s("b", "2", "a", "1")) || dexKeyHash("list", s("a", "b")) == dexKeyHash("list", s("b", "a")) || dexKeyHash("set", s("ab", "c")) == dexKeyHash("set", s("a", "bc")) {
		t.Error("order and edges of elements")
	}
}

// ---------------------------------------------------------------- activity and checks

func TestDexClusterWaits(t *testing.T) {
	view := func(ss []*actSession, ws ...actWait) *dexActivityView {
		return &dexActivityView{actSnapshot: &actSnapshot{Sessions: ss, Waits: ws}, CanEnd: true}
	}
	c := dexCluster{Engine: dexMySQL, MultiWriter: true, Members: []dexMember{{Label: "p1", ID: "1"}, {Label: "p2", ID: "2"}}}
	one := view([]*actSession{{ID: "5", User: "app", State: "wsrep: replicating and certifying write set", TimeSec: 4}, {ID: "6", User: "app", State: "updating"}})
	two := view([]*actSession{{ID: "5", User: "backup", Command: "Sleep"}, {ID: "2", User: "system user", State: "Waiting for global read lock"}}, actWait{Waiter: "2", Blocker: "5", Kind: "metadata"})
	out := dexMergeActivity(c, []*dexActivityView{one, two}, []dexFlow{{Paused: true}, {Requested: true, Queue: 120}})
	last := out.Waits[len(out.Waits)-1]
	if len(out.Waits) != 2 || last.Kind != "cluster" || last.Waiter != "p1:5" || last.Blocker != "p2:5" || !strings.Contains(last.Object, "p2 has 120") {
		t.Errorf("%+v", out.Waits)
	}
	if s := out.Sessions[0]; s.Member != "p1" || s.MemberSession != "5" || !s.Waiting || s.BlockedBy[0] != "p2:5" || one.Sessions[0].ID != "5" {
		t.Errorf("%+v", s)
	}
	// Without a pause, a commit on its way is not a wait.
	if w := dexClusterWaits(c, []*dexActivityView{one, two}, []dexFlow{{}, {}}); len(w) != 0 {
		t.Errorf("%+v", w)
	}
	toi := view([]*actSession{{ID: "9", User: "app", State: "Waiting to execute in isolation mode"}})
	alt := view([]*actSession{{ID: "3", User: "dba", State: "altering table"}})
	alt.DDL = []actDDL{{Session: "3"}}
	if w := dexClusterWaits(c, []*dexActivityView{toi, alt}, []dexFlow{{}, {}}); len(w) != 1 || w[0].Blocker != "p2:3" {
		t.Errorf("%+v", w)
	}
	pg := view([]*actSession{{ID: "1", User: "app", State: "IPC: SyncRep"}})
	if w := dexClusterWaits(dexCluster{Engine: dexPostgres, Members: c.Members}, []*dexActivityView{pg, nil}, []dexFlow{{}, {}}); len(w) != 1 || !strings.Contains(w[0].Object, "standby") {
		t.Errorf("%+v", w)
	}
}

func TestDexMembersActivityAndChecksLive(t *testing.T) {
	for engine, node := range map[string]string{dexMySQL: "r1", dexPostgres: "p1", dexValkey: "s1"} {
		t.Run(engine, func(t *testing.T) {
			app, st := membersLive(t, engine)
			id := fmt.Sprintf("%d~n~%s", st.ID, node)
			r := membersCall(t, app, "GET", "/api/dbexplorer/connections/"+id+"/members/activity", "")
			ss, _ := r["sessions"].([]any)
			ms, _ := dexPath(r, "cluster", "members").([]any)
			if len(ms) != 2 || r["waits"] == nil {
				t.Fatalf("%v", r)
			}
			for _, s := range ss {
				if m := dexStr(dexPath(s, "member")); m == "" || !strings.HasPrefix(dexStr(dexPath(s, "id")), m+":") {
					t.Errorf("%v", s)
				}
			}
			check := map[string]string{dexMySQL: "my-", dexPostgres: "pg-", dexValkey: "vk-"}[engine]
			for _, ck := range dexCheckCatalog() {
				if ck.Engine != engine || ck.Galera || ck.Run != nil {
					continue
				}
				r = membersCall(t, app, "POST", "/api/dbexplorer/members/check", `{"connectionId":"`+id+`","checkId":"`+ck.ID+`"}`)
				ms, _ := r["members"].([]any)
				if len(ms) != 2 {
					t.Fatalf("%s %s: %v", check, ck.ID, r)
				}
				if sets, _ := dexPath(r, "result", "sets").([]any); len(sets) == 1 {
					cols, _ := dexPath(sets[0], "columns").([]any)
					if dexStr(dexPath(cols[0], "name")) != "member" {
						t.Errorf("%s: %v", ck.ID, cols)
					}
					return // one check with rows is the shape of all
				}
			}
			t.Error("no check gave rows")
		})
	}
}

func TestDexMergeChecks(t *testing.T) {
	set := func(cols []string, rows ...[]any) dexCheckResult {
		s := dexResultSet{Rows: rows}
		for _, c := range cols {
			s.Columns = append(s.Columns, dexColumn{Name: c})
		}
		return dexCheckResult{Result: dexResult{Sets: []dexResultSet{s}}, Notes: []dexCheckNote{{Row: 0, Text: "look"}}}
	}
	c := dexCluster{Members: []dexMember{{Label: "a"}, {Label: "b"}, {Label: "c"}}}
	out := dexMergeChecks(c, []dexFanned[dexCheckResult]{{Val: set([]string{"x"}, []any{1}, []any{2})}, {Val: set([]string{"y", "x"}, []any{3, 4})}, {Val: dexCheckResult{Reason: "off"}}})
	b, _ := json.Marshal(out.Result.Sets[0].Rows)
	if string(b) != `[["a",1,null],["a",2,null],["b",4,3]]` || len(out.Notes) != 2 || out.Notes[1].Row != 2 || out.Members[2].Reason != "off" {
		t.Errorf("%s %+v", b, out)
	}
}

func TestDexConfSkip(t *testing.T) {
	for name, live := range map[string]string{"wsrep_sst_auth": "********", "innodb_log_checkpoint_now": "OFF", "innodb_buffer_pool_load_abort": "OFF"} {
		if !dexConfSkip(name, live) {
			t.Errorf("%s is held against the file", name)
		}
	}
	for name, live := range map[string]string{"init_connect": "", "max_connections": "151", "log_bin": "*x*"} {
		if dexConfSkip(name, live) {
			t.Errorf("%s is left out", name)
		}
	}
}
