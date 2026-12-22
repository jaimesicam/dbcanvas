package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDexProxyKind(t *testing.T) {
	for kind, want := range map[string]string{"proxysql": "proxysql", "k8s-proxysql": "proxysql", "k8s-pgbouncer-app": "pgbouncer", "k8s-pgbouncer": "pgbouncer", "pgbouncer": "pgbouncer",
		"haproxy-write": "haproxy", "k8s-haproxy": "haproxy", "router-ro": "router", "k8s-router": "router", "k8s-primary": "", "k8s-pod": "", "pxc": "", "psmdb": "", "": ""} {
		if got := dexProxyKind(kind); got != want {
			t.Errorf("%s: %q, want %q", kind, got, want)
		}
	}
	svc := dexTarget{K8s: &k8sEndpoint{}, Conn: dexConnection{Engine: dexMySQL, Kind: "k8s-member"}}
	pod := svc
	pod.PodVia, pod.Conn.Kind = "c", "k8s-pod"
	mongo := svc
	mongo.Conn.Engine = dexMongoDB
	if !dexThroughProxy(svc) || svc.pooled() || dexThroughProxy(pod) || dexThroughProxy(mongo) {
		t.Error("a Service has several pods behind it, a pod is one server, and MongoDB's driver is not asked")
	}
	if !dexSameServer("127.0.0.1:20000", "10.0.0.4:20000") || dexSameServer("127.0.0.1:20000", "10.0.0.4:20010") || dexSameServer("10.0.0.3:5432", "10.0.0.4:5432") || dexSameServer("a:1", "b:1") {
		t.Error("two names of one server")
	}
}

// dexKubeStack is a stack with one operator's cluster, known from the caches as if kubectl had been
// asked: ProxySQL and HAProxy in front of three PXC pods, and PgBouncer in front of two PostgreSQL ones.
func dexKubeStack(t *testing.T, engine string) (*App, Stack) {
	t.Helper()
	a := newTestApp(t)
	a.docker = NewDocker(filepath.Join(t.TempDir(), "none.sock"))
	st, err := a.store.CreateStack("kube", ttlLongest, nil, []byte(`{"frames":[{"id":"fk","type":"k3d","label":"k"}],"nodes":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	ep := func(kind, svc string, engine, user string) k8sEndpoint {
		return k8sEndpoint{StackID: st.ID, FrameID: "fk", ServerID: "srv", Namespace: "ns", CRName: "c", Operator: map[string]string{dexMySQL: "pxc", dexPostgres: "pg"}[engine],
			Engine: engine, Kind: kind, Service: svc, Label: "k · " + svc, Role: "proxy", Addr: "172.20.0.9", Port: 3306, User: user, Pass: "x"}
	}
	eps := []k8sEndpoint{ep("proxysql", "c-proxysql", engine, "root"), ep("haproxy", "c-haproxy", engine, "root"), ep("member", "c-pxc", engine, "root")}
	pods := `{"metadata":{"name":"c-pxc-0","labels":{"app.kubernetes.io/instance":"c","app.kubernetes.io/component":"pxc"}},"status":{"podIP":"10.42.0.7","conditions":[{"type":"Ready","status":"True"}]}},
	 {"metadata":{"name":"c-pxc-1","labels":{"app.kubernetes.io/instance":"c","app.kubernetes.io/component":"pxc"}},"status":{"podIP":"10.42.0.8","conditions":[{"type":"Ready","status":"True"}]}},
	 {"metadata":{"name":"c-pxc-2","labels":{"app.kubernetes.io/instance":"c","app.kubernetes.io/component":"pxc"}},"status":{"podIP":"","conditions":[{"type":"Ready","status":"False"}]}},
	 {"metadata":{"name":"c-proxysql-0","labels":{"app.kubernetes.io/instance":"c","app.kubernetes.io/component":"proxysql"}},"status":{"podIP":"10.42.0.9","conditions":[{"type":"Ready","status":"True"}]}}`
	if engine == dexPostgres {
		eps = []k8sEndpoint{ep("pgbouncer-app", "c-pgbouncer", engine, "app"), ep("primary", "c-ha", engine, "postgres")}
		pod := func(name, ip string) string {
			return `{"metadata":{"name":"` + name + `","labels":{"postgres-operator.crunchydata.com/cluster":"c","postgres-operator.crunchydata.com/data":"postgres","postgres-operator.crunchydata.com/instance":"i"}},"status":{"podIP":"` + ip + `","conditions":[{"type":"Ready","status":"True"}]}}`
		}
		pods = pod("c-instance1-aa-0", "10.42.0.7") + "," + pod("c-instance1-bb-0", "10.42.0.8")
	}
	var list []dexPod
	if err := json.Unmarshal([]byte("["+pods+"]"), &list); err != nil {
		t.Fatal(err)
	}
	key := k8sCacheKey(st.ID, "fk")
	k8sEndpointCache.Lock()
	k8sEndpointCache.m[key] = k8sEndpointCacheEntry{at: time.Now().Add(time.Hour), list: eps}
	k8sEndpointCache.Unlock()
	dexPodCache.Lock()
	dexPodCache.m["srv ns"] = dexPodList{time.Now().Add(time.Hour), list}
	dexPodCache.Unlock()
	t.Cleanup(func() {
		k8sEndpointCache.Lock()
		delete(k8sEndpointCache.m, key)
		k8sEndpointCache.Unlock()
		dexPodCache.Lock()
		delete(dexPodCache.m, "srv ns")
		dexPodCache.Unlock()
	})
	return a, st
}

// Behind a proxy an operator runs, the server is a pod, and what goes beside a session is opened there.
func TestDexKubeProxyPods(t *testing.T) {
	a, st := dexKubeStack(t, dexMySQL)
	ctx := context.Background()
	for _, svc := range []string{"c-proxysql", "c-haproxy", "c-pxc"} {
		tg, err := a.dexResolve(ctx, dexRef{StackID: st.ID, Shape: dexShapeK8s, Target: "fk", Extra: svc}.String())
		if err != nil {
			t.Fatal(err)
		}
		if got := a.dexServersBehind(ctx, tg); len(got) != 2 || got[0].PodVia != "srv" {
			t.Fatalf("%s: %+v", svc, got)
		}
		m, ok := a.dexMemberByServer(ctx, tg, "c-pxc-1:3306")
		if !ok || m.Conn.Label != "c-pxc-1" || m.K8s.Addr != "10.42.0.8" || m.User != "root" {
			t.Errorf("%s: %v %+v", svc, ok, m)
		}
		if _, ok := a.dexMemberByServer(ctx, tg, "c-pxc-2:3306"); ok {
			t.Errorf("%s: a pod that is not ready was named", svc)
		}
		m, ok = a.dexOnServer(ctx, tg, "else:3306")
		if ok != (svc == "c-pxc") || ok && m.Conn.ID != tg.Conn.ID {
			t.Errorf("%s: a server that is not known: %v %+v", svc, ok, m.Conn)
		}
		s := &dexSession{ID: "s", Target: tg, Engine: dexMySQL, server: "c-pxc-1:3306", standing: "replica", tx: dexTxState{State: "none"}}
		in := s.info()
		switch svc {
		case "c-proxysql":
			if !in.Pooled || !strings.Contains(in.Note, "Through ProxySQL") || in.Standing != "" {
				t.Errorf("%+v", in)
			}
		case "c-haproxy":
			if in.Pooled || !strings.Contains(in.Note, "Through HAProxy, which put this session on c-pxc-1:3306") {
				t.Errorf("%+v", in)
			}
		default:
			if in.Pooled || !strings.Contains(in.Note, "a Kubernetes Service, which put") {
				t.Errorf("%+v", in)
			}
		}
	}
	tg, _ := a.dexResolve(ctx, dexRef{StackID: st.ID, Shape: dexShapeK8s, Target: "fk", Extra: "c-proxysql"}.String())
	if _, err := a.dexKillRun(ctx, dexKillRequest{ConnectionID: tg.Conn.ID, ID: "7", Mode: "session"}); err == nil || !strings.Contains(err.Error(), "does not reach it") {
		t.Errorf("a KILL through ProxySQL: %v", err)
	}

	// A pooler knows the application's role only; the pods are opened as the administrator.
	a, st = dexKubeStack(t, dexPostgres)
	tg, err := a.dexResolve(ctx, dexRef{StackID: st.ID, Shape: dexShapeK8s, Target: "fk", Extra: "c-pgbouncer"}.String())
	if err != nil || !tg.pooled() {
		t.Fatalf("%v %+v", err, tg.Conn)
	}
	if m, ok := a.dexMemberByServer(ctx, tg, "10.42.0.8:5432"); !ok || m.Conn.Label != "c-instance1-bb-0" || m.User != "postgres" {
		t.Errorf("%v %+v", ok, m)
	}
	tg.Conn.Transport, tg.Conn.Exposable = "exec", true
	if why := dexSessionable(tg); !strings.Contains(why, "Expose it") {
		t.Error(why)
	}
}

// dexAIOStack is an All-in-One node with two clusters and a proxy of each kind.
func dexAIOStack(t *testing.T, a *App, ports map[string]int) Stack {
	t.Helper()
	st, err := a.store.CreateStack("aio", ttlLongest, nil, []byte(`{"frames":[],"nodes":[{"id":"n1","type":"aio","label":"all","aioInstances":[
	  {"id":"i1","kind":"psrepl","name":"repl","members":2},{"id":"i2","kind":"patroni","name":"pat","members":2},{"id":"i3","kind":"proxysql","name":"px","members":1,"backendInstanceId":"i1"},
	  {"id":"i4","kind":"haproxy","name":"ha","backendInstanceId":"i2"},{"id":"i5","kind":"haproxy","name":"lost","backendInstanceId":"gone"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	in := func(inst, kind, group, role string, client, admin, check int) aioInstanceRuntime {
		return aioInstanceRuntime{Inst: inst, Kind: kind, Family: aioFamilyOf(kind), Group: group, Role: role, FQDN: inst + ".example.net", Ready: true, Ports: aioPorts{Client: client, Admin: admin, Check: check}}
	}
	cfg, _ := json.Marshal(aioConfig{Instances: []aioInstanceRuntime{in("repl-n1", "psrepl", "repl", "primary", ports["my1"], 0, 0), in("repl-n2", "psrepl", "repl", "replica", ports["my2"], 0, 0),
		in("pat-n1", "patroni", "pat", "primary", ports["pg1"], 0, 0), in("pat-n2", "patroni", "pat", "replica", ports["pg2"], 0, 0), in("px", "proxysql", "", "", ports["px"], 9001, 0),
		in("ha", "haproxy", "", "", ports["haw"], 9002, ports["har"]), in("lost", "haproxy", "", "", 1, 2, 3)}})
	sec, _ := json.Marshal(pxcSecrets{AdminUser: "admin", AdminPassword: "s3cret", AppUser: "app", AppPassword: "apppw", ClusterUser: "cluster", ClusterPassword: "c"})
	if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", ContainerID: "box", State: DeployRunning, Secrets: sec, Config: cfg}); err != nil {
		t.Fatal(err)
	}
	got, _ := a.store.GetStack(st.ID)
	return got
}

func TestDexAIOProxies(t *testing.T) {
	a := newTestApp(t)
	a.docker = NewDocker(filepath.Join(t.TempDir(), "none.sock"))
	ctx := context.Background()
	st := dexAIOStack(t, a, map[string]int{"my1": 20000, "my2": 20010, "pg1": 21000, "pg2": 21010, "px": 16000, "haw": 18000, "har": 18001})
	var got []string
	for _, tg := range a.dexStackTargets(ctx, st) {
		if tg.proxy() != "" {
			got = append(got, fmt.Sprintf("%s %s %s %d %s", strings.TrimPrefix(tg.Conn.ID, fmt.Sprint(st.ID, "~aio~n1~")), tg.Conn.Kind, tg.Conn.Engine, tg.Port, tg.User))
		}
	}
	if want := "px.client proxysql mysql 16000 app|ha.write haproxy-write postgres 18000 postgres|ha.read haproxy-read postgres 18001 postgres"; strings.Join(got, "|") != want {
		t.Fatalf("%s\nwant %s", strings.Join(got, "|"), want)
	}
	res := func(extra string) dexTarget {
		t.Helper()
		tg, err := a.dexResolve(ctx, dexRef{StackID: st.ID, Shape: dexShapeAIO, Target: "n1", Extra: extra}.String())
		if err != nil {
			t.Fatal(err)
		}
		return tg
	}
	px, ha := res("px.client"), res("ha.read")
	// Every instance has the node's host name, and PostgreSQL is reached over loopback: the port tells.
	if m, ok := a.dexMemberByServer(ctx, px, "all:20010"); !ok || m.Conn.Label != "all / repl-n2" || a.dexCallsItself(ctx, m, "x") != "all:20010" {
		t.Errorf("%v %+v", ok, m.Conn)
	}
	if m, ok := a.dexMemberByServer(ctx, ha, "127.0.0.1:21000"); !ok || m.Conn.Label != "all / pat-n1" {
		t.Errorf("%v %+v", ok, m.Conn)
	}
	if c := a.dexClusterOf(ctx, px); memberLabels(c) != "repl-n1 repl-n2" || c.Name != "repl" {
		t.Errorf("%s %+v", memberLabels(c), c)
	}
	if c := a.dexClusterOf(ctx, ha); memberLabels(c) != "pat-n1 pat-n2" {
		t.Errorf("%s %+v", memberLabels(c), c)
	}
	taps, _, err := dexOutTaps(ha, buildDoc(st), "21010", 40000, nil)
	if err != nil || len(taps) != 1 || taps[0].Role != pktPathProxy || taps[0].Iface != "any" || !strings.Contains(taps[0].Filter, "port 18001") || !strings.Contains(taps[0].Filter, "port 21010 and port 40000") || pktValidatePathFilter(taps[0].Filter) != nil {
		t.Errorf("%v %+v", err, taps)
	}
	if _, node, err := dexNbRunnerNode(px.Conn.ID); err != nil || node != "proxy:"+px.Conn.ID {
		t.Errorf("%s %v", node, err)
	}
	// The other tools take it as they take any proxy.
	if engine, id, _, user, _, port, err := a.resolveProxyTarget(st.ID, px.Conn.ID); err != nil || engine != dexMySQL || id != "box" || user != "app" || port != 16000 {
		t.Errorf("%s %s %s %d %v", engine, id, user, port, err)
	}
}

func TestDexProxySQLInFrontOfPostgres(t *testing.T) {
	for _, mode := range []string{"", "primary"} {
		a := newTestApp(t)
		st, err := a.store.CreateStack("pg", ttlLongest, nil, []byte(`{"frames":[{"id":"fp","type":"patroni","label":"pat"}],"nodes":[{"id":"p1","type":"patroni","label":"pg-1","frameId":"fp"},{"id":"p2","type":"patroni","label":"pg-2","frameId":"fp"},
		  {"id":"psq","type":"proxysql","label":"psq","mode":"`+mode+`"}],"edges":[{"id":"e","type":"directional","from":{"node":"fp"},"to":{"node":"psq"}}]}`))
		if err != nil {
			t.Fatal(err)
		}
		sec, _ := json.Marshal(pgSecrets{SuperUser: "postgres", SuperPassword: "s3cret"})
		for _, n := range []string{"p1", "p2", "psq"} {
			if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n, ContainerID: "c-" + n, State: DeployRunning, Secrets: sec, Config: []byte(`{}`)}); err != nil {
				t.Fatal(err)
			}
		}
		st, _ = a.store.GetStack(st.ID)
		tg, err := a.dexResolve(context.Background(), dexRef{StackID: st.ID, Shape: dexShapeProxySQL, Target: "psq"}.String())
		if err != nil || tg.Conn.Engine != dexPostgres || tg.Port != proxysqlPGPort || tg.ContainerID != "c-psq" || tg.User != "postgres" || !tg.pooled() {
			t.Fatalf("%v %+v", err, tg)
		}
		if strings.Contains(tg.Conn.Note, "each SELECT") != (mode == "") {
			t.Error(tg.Conn.Note)
		}
		if c := a.dexClusterOf(context.Background(), tg); memberLabels(c) != "pg-1 pg-2" {
			t.Errorf("%s %+v", memberLabels(c), c)
		}
		plan, err := pktProposePath(st.ID, buildDoc(st), "", "psq", nil, map[string]string{"p1": "10.0.0.1", "p2": "10.0.0.2", "psq": "10.0.0.3"})
		if err != nil || len(plan.Taps) < 3 || plan.Taps[0].Port != proxysqlPGPort || plan.Taps[0].Engine != dexPostgres {
			t.Errorf("%v %+v", err, plan.Taps)
		}
	}
	q := dexProxyWhoFor(dexPostgres, "o'k")
	if strings.Contains(q, "mysql") || !strings.Contains(q, "coalesce(database, '')") || !strings.Contains(q, "stats_pgsql_query_digest WHERE username = 'o''k'") {
		t.Error(q)
	}
}

// Through a real ProxySQL 3: DEX_TEST_PROXYSQL is "<mysql port>,<postgres port>,<mysql member 2>,<postgres
// member 2>,<user>:<password>", on 127.0.0.1, with the servers of DEX_TEST_MYSQL and DEX_TEST_PG as writers
// (hostgroup 10) and the second ones as readers (20), SELECT sent to 20 and SELECT … FOR UPDATE to 10.
func TestDexProxySQLLive(t *testing.T) {
	f := strings.Split(os.Getenv("DEX_TEST_PROXYSQL"), ",")
	if len(f) != 5 {
		t.Skip("DEX_TEST_PROXYSQL is not set")
	}
	port := func(s string) int { return int(dexIntText(s)) }
	my1, pg1 := os.Getenv("DEX_TEST_MYSQL"), os.Getenv("DEX_TEST_PG")
	my1, _, _ = strings.Cut(my1[strings.LastIndexByte(my1, ':')+1:], ")")
	pg1, _, _ = strings.Cut(pg1[strings.LastIndexByte(pg1, ':')+1:], "/")
	user, pass, _ := strings.Cut(f[4], ":")
	old := dexOpenStub
	dexOpenStub = func(ctx context.Context, tg dexTarget) (dexAdapter, error) {
		caps := dexCapsFor(tg.Conn.Engine, false)
		if tg.Conn.Engine == dexMySQL {
			db, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(127.0.0.1:%d)/?parseTime=true&sql_mode=%%27%%27&allowNativePasswords=true", user, pass, tg.Port))
			if err != nil {
				return nil, err
			}
			db.SetMaxOpenConns(4)
			return &dexMySQLAdapter{db: db, caps: caps}, nil
		}
		mode := ""
		if tg.proxy() == "proxysql" {
			mode = "&default_query_exec_mode=simple_protocol"
		}
		return &dexPGAdapter{t: &dexPGNet{dsn: func(d string) string {
			return fmt.Sprintf("postgres://%s:%s@127.0.0.1:%d/%s?sslmode=prefer%s", user, pass, tg.Port, d, mode)
		}}, defaultDB: "postgres", caps: caps}, nil
	}
	t.Cleanup(func() { dexOpenStub = old })
	a := newTestApp(t)
	st := dexAIOStack(t, a, map[string]int{"my1": port(my1), "my2": port(f[2]), "pg1": port(pg1), "pg2": port(f[3]), "px": port(f[0]), "haw": port(f[1]), "har": 1})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			clear(dexWhoCache.node)
			extra := map[string]string{dexMySQL: "px.client", dexPostgres: "ha.write"}[engine]
			tg, err := a.dexResolve(ctx, dexRef{StackID: st.ID, Shape: dexShapeAIO, Target: "n1", Extra: extra}.String())
			if err != nil {
				t.Fatal(err)
			}
			tg.Conn.Kind = "proxysql"
			writer, reader := "all / repl-n1", "all / repl-n2"
			sleep := "SELECT SLEEP(20) FOR UPDATE"
			if engine == dexPostgres {
				writer, reader, sleep = "all / pat-n1", "all / pat-n2", "SELECT pg_sleep(20) FOR UPDATE"
			}
			s := dexLiveSession(t, a, tg, map[string]string{dexPostgres: "postgres"}[engine])
			if in := s.info(); in.ServerID == "" || in.Isolation == "" || !in.Pooled || in.Standing != "" {
				t.Errorf("%+v", in)
			}
			who := func(q string) dexWho {
				t.Helper()
				req := dexQueryRequest{SQL: q, Database: s.DB}
				r := a.dexSessionQuery(ctx, s, req)
				if r.Error != nil {
					t.Fatalf("%s: %v", q, r.Error)
				}
				a.dexWhoAnswered(ctx, s, req, &r)
				w, _ := r.Extra["who"].(dexWho)
				return w
			}
			if w := who("SELECT 1"); w.Label != reader || !w.Guess {
				t.Errorf("a read: %+v", w)
			}
			if w := who("SELECT 1 FOR UPDATE"); w.Label != writer || !w.Guess {
				t.Errorf("a locking read: %+v", w)
			}
			// In a transaction the server is known, and so is what it holds.
			who("BEGIN")
			if w := who("SELECT 2"); w.Label != writer || w.Guess {
				t.Errorf("in a transaction: %+v", w)
			}
			if engine == dexPostgres {
				who("LOCK TABLE pg_catalog.pg_description IN ACCESS SHARE MODE")
				out := map[string]any{}
				if a.dexHolding(ctx, s, s.info(), out); out["unknown"] != nil || out["tablesLocked"] == nil || out["tablesLocked"].(int64) < 1 {
					t.Errorf("held: %+v", out)
				}
			}
			who("ROLLBACK")

			// A statement is found on the member that runs it, and ended there.
			for _, x := range []struct{ q, on string }{{sleep, writer}, {strings.TrimSuffix(sleep, " FOR UPDATE"), reader}} {
				run, stop := context.WithTimeout(ctx, 40*time.Second)
				done := make(chan dexResult, 1)
				start := time.Now()
				go func() { done <- a.dexSessionQuery(run, s, dexQueryRequest{SQL: x.q, Database: s.DB, TimeoutS: 60}) }()
				var ad dexAdapter
				var id string
				var release func()
				for i := 0; i < 50; i++ {
					if ad, id, release, err = a.dexSessionBackend(ctx, s); err == nil {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				if err != nil {
					t.Fatalf("%s: %v", x.q, err)
				}
				if m, ok := a.dexMemberByServer(ctx, tg, dexServerOf(ctx, ad)); !ok || m.Conn.Label != x.on {
					t.Errorf("%s runs on %s as %s", x.q, m.Conn.Label, id)
				}
				release()
				w := &dexWatch{since: time.Now()}
				v, err := a.dexWaitRead(ctx, s, w)
				if err != nil || v.ServerID != id {
					t.Errorf("the waiting panel: %v %+v, wanted session %s", err, v, id)
				}
				w.leave()
				if err := a.dexSessionKill(ctx, s); err != nil {
					t.Error(err)
				}
				<-done
				stop()
				if d := time.Since(start); d > 12*time.Second {
					t.Errorf("%s was not ended: %s", x.q, d)
				}
			}
			if r := a.dexSessionQuery(ctx, s, dexQueryRequest{SQL: "SELECT 5", Database: s.DB}); r.Error != nil {
				t.Errorf("after a cancel: %v", r.Error)
			}
			// Activity is one member's list, read there.
			ad, err := a.dexOpen(ctx, tg)
			if err != nil {
				t.Fatal(err)
			}
			defer ad.Close()
			one, m, why, stop := a.dexOneServer(ctx, ad, tg)
			defer stop()
			if why != "" || one == ad || m.Conn.Label != reader {
				t.Errorf("%q %+v", why, m.Conn)
			}
			r := a.dexMoreRead(ctx, s, dexMoreRequest{dexQueryRequest: dexQueryRequest{SessionID: s.ID, Database: s.DB, SQL: "SELECT 1", Limit: 5}})
			if in := dexMoreInfoOf(t, r); in.How != "again" {
				t.Errorf("%+v", in)
			}
		})
	}
}
