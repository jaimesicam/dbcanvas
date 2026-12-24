package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// ---- made-up answers of kubectl

func pwSecret(name string, labels map[string]string, vals map[string]string) map[string]any {
	data := map[string]any{}
	for k, v := range vals {
		if raw, ok := strings.CutPrefix(v, "raw:"); ok {
			data[k] = raw
			continue
		}
		data[k] = base64.StdEncoding.EncodeToString([]byte(v))
	}
	return map[string]any{"kind": "Secret", "metadata": map[string]any{"name": name, "labels": labels}, "data": data}
}

func pwPod(name, phase string, labels map[string]string, containers ...string) map[string]any {
	cs := []any{}
	for _, c := range containers {
		cs = append(cs, map[string]any{"name": c})
	}
	return map[string]any{"kind": "Pod", "metadata": map[string]any{"name": name, "labels": labels},
		"spec": map[string]any{"containers": cs}, "status": map[string]any{"phase": phase}}
}

func pwCR(ns, name string, spec map[string]any) map[string]any {
	return map[string]any{"kind": "Cluster", "metadata": map[string]any{"name": name, "namespace": ns}, "spec": spec}
}

func pwList(items ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"kind": "List", "items": items})
	return string(b)
}

func pwFrame(op string, cfg k3dConfig) stackPwFrame {
	cfg.Operator, cfg.Cluster, cfg.Role = op, "s1-lab", "server"
	return stackPwFrame{Frame: designFrame{ID: "f1", Type: "k3d", Label: "lab", K3DOperator: op}, Cfg: cfg,
		Members: []designNode{{ID: "n1", Label: "k1"}, {ID: "n2", Label: "k2"}}, State: DeployRunning, ServerID: "cid"}
}

func pwAnswers(answers map[string]string) stackPwKubectl {
	return func(_ context.Context, args ...string) (string, string, int, error) {
		line := strings.Join(args, " ")
		for k, v := range answers {
			if strings.HasPrefix(line, k) {
				return v, "", 0, nil
			}
		}
		return "", "unexpected: " + line, 1, nil
	}
}

// pwCheck holds what is true of every answer: no command has a password in it, and Hide secrets
// masks each password and leaves the names.
func pwCheck(t *testing.T, groups []stackPwGroup) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"groups": groups})
	if err != nil {
		t.Fatal(err)
	}
	var v any
	json.Unmarshal(b, &v)
	masked, _ := json.Marshal(scrubJSON(v, false))
	ids := map[string]bool{}
	for _, g := range groups {
		if ids[g.ID] || g.ID == "" {
			t.Errorf("group id %q is empty or used twice", g.ID)
		}
		ids[g.ID] = true
		if g.Accounts == nil {
			t.Errorf("%s: accounts is nil", g.Name)
		}
		for _, acc := range g.Accounts {
			for _, h := range groups {
				for _, other := range h.Accounts {
					if strings.Contains(acc.Command+acc.Link+h.Note, other.Password) {
						t.Errorf("%s: a password is outside its field", acc.User)
					}
				}
			}
			if strings.Contains(string(masked), acc.Password) {
				t.Errorf("%s: the password is not masked", acc.User)
			}
			if !strings.Contains(string(masked), `"user":"`+acc.User+`"`) || acc.From != "" && !strings.Contains(string(masked), acc.From) {
				t.Errorf("%s: the account's name or place is masked", acc.User)
			}
		}
	}
}

// pwRows is a group's accounts in a line each: user, password, i for internal, 0 for initial.
func pwRows(g stackPwGroup) string {
	var out []string
	for _, a := range g.Accounts {
		s := a.User + "=" + a.Password
		if a.Internal {
			s += " i"
		}
		if a.Initial {
			s += " 0"
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

func pwCommand(g stackPwGroup, user string) string {
	for _, a := range g.Accounts {
		if a.User == user {
			return a.Command
		}
	}
	return "no such account"
}

func TestStackClusterPasswordsPerOperator(t *testing.T) {
	const run = "docker exec -it k3d-s1-lab-server-0 kubectl -n db exec -it "
	inst := func(c string) map[string]string { return map[string]string{"app.kubernetes.io/instance": c} }
	pgl := func(cluster, user string) map[string]string {
		return map[string]string{"postgres-operator.crunchydata.com/cluster": cluster, "postgres-operator.crunchydata.com/pguser": user, "postgres-operator.crunchydata.com/role": "pguser"}
	}
	pgPod := func(role string) map[string]string {
		return map[string]string{"postgres-operator.crunchydata.com/cluster": "c1", "postgres-operator.crunchydata.com/role": role}
	}
	mysql := map[string]string{"root": "sample-root-41", "monitor": "sample-monitor-42", "xtrabackup": "sample-xb-43", "proxyadmin": "sample-proxy-44",
		"pmmserverkey": "sample-pmm-45", "pmmservertoken": "sample-pmm-46", "heartbeat": "sample-hb-47"}
	for _, tc := range []struct {
		name, op string
		cfg      k3dConfig
		items    []map[string]any
		state    string
		rows     string
		note     string            // a part of it
		commands map[string]string // user -> command
		uses     map[string]string // user -> use
	}{
		{name: "pxc behind ProxySQL", op: "pxc", cfg: k3dConfig{Proxy: "proxysql"}, state: stackPwReady,
			items: []map[string]any{pwCR("db", "c1", nil), pwSecret("c1-secrets", nil, mysql), pwSecret("internal-c1", nil, map[string]string{"root": "sample-old-1"}),
				pwPod("c10-pxc-0", "Running", inst("c10"), "pxc"), pwPod("c1-pxc-0", "Pending", inst("c1"), "pxc"), pwPod("c1-pxc-1", "Running", inst("c1"), "logs", "pxc"),
				pwPod("c1-proxysql-0", "Running", inst("c1"), "pxc-monit", "proxysql")},
			rows: "root=sample-root-41\nmonitor=sample-monitor-42 i\nxtrabackup=sample-xb-43 i\nheartbeat=sample-hb-47 i\nproxyadmin=sample-proxy-44",
			commands: map[string]string{"root": run + "c1-pxc-1 -c pxc -- mysql -u root -p",
				"proxyadmin": run + "c1-proxysql-0 -c proxysql -- mysql --no-defaults -h127.0.0.1 -P6032 --protocol=tcp -u proxyadmin -p"}},
		{name: "pxc behind HAProxy, the cr's own Secret, no pod", op: "pxc", cfg: k3dConfig{Proxy: "haproxy"}, state: stackPwReady,
			items: []map[string]any{pwCR("db", "c1", map[string]any{"secretsName": "mine"}), pwSecret("mine", nil, mysql), pwSecret("c1-secrets", nil, map[string]string{"root": "sample-old-1"})},
			rows:  "root=sample-root-41\nmonitor=sample-monitor-42 i\nxtrabackup=sample-xb-43 i\nheartbeat=sample-hb-47 i", commands: map[string]string{"root": ""}},
		{name: "ps, on its primary, one value broken", op: "ps", state: stackPwReady,
			items: []map[string]any{pwSecret("c1-secrets", nil, map[string]string{"root": "sample-root-41", "operator": "raw:%%%", "replication": "sample-repl-42"}),
				pwPod("c1-mysql-0", "Running", inst("c1"), "mysql"),
				pwPod("c1-mysql-1", "Running", map[string]string{"app.kubernetes.io/instance": "c1", "mysql.percona.com/primary": "true"}, "mysql")},
			rows: "root=sample-root-41\nreplication=sample-repl-42 i", note: "operator", commands: map[string]string{"root": run + "c1-mysql-1 -c mysql -- mysql -u root -p"}},
		{name: "psmdb, a user without a password", op: "psmdb", state: stackPwReady,
			items: []map[string]any{pwSecret("c1-secrets", nil, map[string]string{"MONGODB_DATABASE_ADMIN_USER": "databaseAdmin", "MONGODB_DATABASE_ADMIN_PASSWORD": "sample-dba-41",
				"MONGODB_USER_ADMIN_USER": "userAdmin", "MONGODB_USER_ADMIN_PASSWORD": "sample-ua-42", "MONGODB_CLUSTER_ADMIN_USER": "clusterAdmin", "MONGODB_CLUSTER_ADMIN_PASSWORD": "sample-ca-43",
				"MONGODB_BACKUP_USER": "backup", "MONGODB_SEARCH_USER": "search", "MONGODB_SEARCH_PASSWORD": "sample-se-44", "PMM_SERVER_API_KEY": "sample-pmm-45"}),
				pwPod("c1-cfg-0", "Running", map[string]string{"app.kubernetes.io/instance": "c1", "app.kubernetes.io/component": "cfg"}, "mongod"),
				pwPod("c1-rs0-0", "Running", map[string]string{"app.kubernetes.io/instance": "c1", "app.kubernetes.io/component": "mongod"}, "mongod")},
			rows:     "databaseAdmin=sample-dba-41\nuserAdmin=sample-ua-42\nclusterAdmin=sample-ca-43 i\nsearch=sample-se-44 i",
			commands: map[string]string{"databaseAdmin": run + "c1-rs0-0 -c mongod -- mongosh -u databaseAdmin --authenticationDatabase admin"}},
		{name: "psmdb that requires TLS has no command", op: "psmdb", state: stackPwReady,
			items: []map[string]any{pwCR("db", "c1", map[string]any{"tls": map[string]any{"mode": "requireTLS"}}),
				pwSecret("c1-secrets", nil, map[string]string{"MONGODB_DATABASE_ADMIN_USER": "databaseAdmin", "MONGODB_DATABASE_ADMIN_PASSWORD": "sample-dba-41"}),
				pwPod("c1-mongos-0", "Running", inst("c1"), "mongos")},
			rows: "databaseAdmin=sample-dba-41", commands: map[string]string{"databaseAdmin": ""}},
		{name: "pg, with a user added later", op: "pg", state: stackPwReady,
			items: []map[string]any{pwSecret("c1-pguser-app", pgl("c1", "app"), map[string]string{"user": "app", "password": "sample-app-41", "dbname": "shop"}),
				pwSecret("c1-pguser-later", pgl("c1", "later"), map[string]string{"password": "sample-later-42"}),
				pwSecret("c1-pguser-odd", nil, map[string]string{"user": "odd name", "password": "sample-odd-43"}),
				pwSecret("c1-pguser-new", pgl("c1", "new"), map[string]string{"user": "new"}),
				pwSecret("c1-pguser-postgres", pgl("c1", "postgres"), map[string]string{"user": "postgres", "password": "sample-pg-44"}),
				pwSecret("c1-pguser-x-pguser-y", pgl("c1-pguser-x", "y"), map[string]string{"user": "y", "password": "sample-other-45"}),
				pwSecret("c1-pgbouncer", nil, map[string]string{"pgbouncer-password": "sample-pool-46"}),
				pwPod("c1-instance1-a-0", "Running", pgPod("replica"), "database"), pwPod("c1-instance1-b-0", "Running", pgPod("primary"), "database"), pwPod("c1-pgbouncer-0", "Running", pgPod("pgbouncer"), "pgbouncer")},
			rows: "postgres=sample-pg-44\napp=sample-app-41\nlater=sample-later-42\nodd name=sample-odd-43",
			commands: map[string]string{"app": run + "c1-instance1-b-0 -c database -- psql -h 127.0.0.1 -U app -d shop -W",
				"later": run + "c1-instance1-b-0 -c database -- psql -h 127.0.0.1 -U later -d postgres -W", "odd name": ""}},
		{name: "pgo, nothing there yet", op: "pgo", state: stackPwError, note: "still be being created"},
		{name: "cnpg with the superuser and Grafana", op: "cnpg", cfg: k3dConfig{CNPGAppSecret: "c1-app", GrafanaUser: "admin", GrafanaURL: "pending"}, state: stackPwReady,
			items: []map[string]any{pwSecret("c1-app", nil, map[string]string{"username": "app", "password": "sample-app-41", "dbname": "app"}),
				pwSecret("c1-superuser", nil, map[string]string{"username": "postgres", "password": "sample-su-42", "dbname": "*"}),
				pwPod("c1-2", "Running", map[string]string{"cnpg.io/cluster": "c1", "cnpg.io/instanceRole": "primary"}, "postgres")},
			rows:     "postgres=sample-su-42\napp=sample-app-41\nadmin=sample-grafana-9 0",
			commands: map[string]string{"app": run + "c1-2 -c postgres -- psql -h 127.0.0.1 -U app -d app -W", "postgres": run + "c1-2 -c postgres -- psql -h 127.0.0.1 -U postgres -d postgres -W"}},
		{name: "pxc with users of its own", op: "pxc", state: stackPwReady,
			items: []map[string]any{pwCR("db", "c1", map[string]any{"users": []any{
				map[string]any{"name": "shop", "dbs": []any{"db1"}, "passwordSecretRef": map[string]any{"name": "shop-pw", "key": "pw"}},
				map[string]any{"name": "plain", "passwordSecretRef": map[string]any{"name": "plain-pw"}},
				map[string]any{"name": "made", "hosts": []any{"10.0.%"}},
				map[string]any{"name": "gone", "passwordSecretRef": map[string]any{"name": "gone-pw"}},
				map[string]any{"name": "nokey", "passwordSecretRef": map[string]any{"name": "shop-pw", "key": "other"}},
				map[string]any{"name": "broken", "passwordSecretRef": map[string]any{"name": "broken-pw"}},
				map[string]any{"name": "root", "passwordSecretRef": map[string]any{"name": "shop-pw", "key": "pw"}}, map[string]any{}, "odd"}}),
				pwSecret("c1-secrets", nil, map[string]string{"root": "sample-root-41"}), pwSecret("shop-pw", nil, map[string]string{"pw": "sample-shop-42"}),
				pwSecret("plain-pw", nil, map[string]string{"password": "sample-plain-43"}), pwSecret("c1-custom-user-secret", nil, map[string]string{"made": "sample-made-44"}),
				pwSecret("broken-pw", nil, map[string]string{"password": "raw:%%%"}), pwPod("c1-pxc-0", "Running", inst("c1"), "pxc")},
			rows:     "root=sample-root-41\nshop=sample-shop-42\nplain=sample-plain-43\nmade=sample-made-44",
			note:     "Left out: gone (no Secret db/gone-pw), nokey (no other in the Secret db/shop-pw), broken (password in the Secret db/broken-pw is not valid base64).",
			uses:     map[string]string{"shop": "applications, on db1", "plain": "applications"},
			commands: map[string]string{"shop": run + "c1-pxc-0 -c pxc -- mysql -u shop -p", "made": ""}},
		{name: "ps with users of its own", op: "ps", state: stackPwReady,
			items: []map[string]any{pwCR("db", "c1", map[string]any{"users": []any{map[string]any{"name": "shop", "dbs": []any{"a", "b", "c", "d"}}, map[string]any{"name": "My_App"}}}),
				pwSecret("c1-secrets", nil, map[string]string{"root": "sample-root-41"}), pwSecret("c1-user-shop", nil, map[string]string{"password": "sample-shop-42"}),
				pwSecret("c1-user-my-app-2666085087", nil, map[string]string{"password": "sample-app-43"})},
			rows: "root=sample-root-41\nshop=sample-shop-42\nMy_App=sample-app-43", uses: map[string]string{"shop": "applications"}},
		{name: "psmdb with users of its own", op: "psmdb", state: stackPwReady,
			items: []map[string]any{pwCR("db", "c1", map[string]any{"users": []any{
				map[string]any{"name": "shop", "db": "auth1", "passwordSecretRef": map[string]any{"name": "shop-pw", "key": "pw"},
					"roles": []any{map[string]any{"name": "readWrite", "db": "db1"}, map[string]any{"name": "dbAdmin", "db": "db1"}, map[string]any{"name": "read", "db": "db2"}}},
				map[string]any{"name": "made", "roles": []any{map[string]any{"name": "read", "db": "db1"}}},
				map[string]any{"name": "cn=ops", "db": "$external"}, map[string]any{"name": "gone", "passwordSecretRef": map[string]any{"name": "gone-pw"}}}}),
				pwSecret("c1-secrets", nil, map[string]string{"MONGODB_DATABASE_ADMIN_USER": "databaseAdmin", "MONGODB_DATABASE_ADMIN_PASSWORD": "sample-dba-41"}),
				pwSecret("shop-pw", nil, map[string]string{"pw": "sample-shop-42"}), pwSecret("c1-custom-user-secret", nil, map[string]string{"made": "sample-made-43"}),
				pwPod("c1-rs0-0", "Running", inst("c1"), "mongod")},
			rows: "databaseAdmin=sample-dba-41\nshop=sample-shop-42\nmade=sample-made-43", note: "Left out: gone (no Secret db/gone-pw).",
			uses: map[string]string{"shop": "applications, on db1, db2; signs in on database auth1", "made": "applications, on db1"},
			commands: map[string]string{"shop": run + "c1-rs0-0 -c mongod -- mongosh -u shop --authenticationDatabase auth1",
				"made": run + "c1-rs0-0 -c mongod -- mongosh -u made --authenticationDatabase admin"}},
		{name: "cnpg with managed roles", op: "cnpg", cfg: k3dConfig{GrafanaUser: "admin", GrafanaURL: "pending"}, state: stackPwReady,
			items: []map[string]any{pwCR("db", "c1", map[string]any{"managed": map[string]any{"roles": []any{
				map[string]any{"name": "shop", "login": true, "passwordSecret": map[string]any{"name": "shop-pw"}},
				map[string]any{"name": "group", "passwordSecret": map[string]any{"name": "group-pw"}},
				map[string]any{"name": "nopass", "login": true},
				map[string]any{"name": "old", "ensure": "absent", "passwordSecret": map[string]any{"name": "shop-pw"}},
				map[string]any{"name": "off", "disablePassword": true, "passwordSecret": map[string]any{"name": "shop-pw"}},
				map[string]any{"name": "other", "login": true, "passwordSecret": map[string]any{"name": "shop-pw"}},
				map[string]any{"name": "gone", "login": true, "passwordSecret": map[string]any{"name": "gone-pw"}}}}}),
				pwSecret("c1-app", nil, map[string]string{"username": "app", "password": "sample-app-41", "dbname": "app"}),
				pwSecret("shop-pw", nil, map[string]string{"username": "shop", "password": "sample-shop-42\n"}),
				pwSecret("group-pw", nil, map[string]string{"username": "group", "password": "sample-group-43"}),
				pwPod("c1-2", "Running", map[string]string{"cnpg.io/cluster": "c1", "cnpg.io/instanceRole": "primary"}, "postgres")},
			rows:     "app=sample-app-41\nshop=sample-shop-42\ngroup=sample-group-43\nadmin=sample-grafana-9 0",
			note:     "Left out: other (username in the Secret db/shop-pw is not other), gone (no Secret db/gone-pw).",
			uses:     map[string]string{"shop": "applications", "group": "applications; login is off for this role"},
			commands: map[string]string{"shop": run + "c1-2 -c postgres -- psql -h 127.0.0.1 -U shop -d postgres -W", "group": ""}},
		{name: "the Secret is missing", op: "psmdb", state: stackPwError, note: "db/c1-secrets is not in the cluster"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.Namespace, tc.cfg.ClusterName = "db", "c1"
			x := pwFrame(tc.op, tc.cfg)
			if tc.op == "cnpg" {
				x.Recorded.GrafanaPassword = "sample-grafana-9"
			}
			groups := x.read(context.Background(), pwAnswers(map[string]string{"-n db get secrets,pods," + opdDoCRs[tc.op].Plural + ".": pwList(tc.items...)}))
			pwCheck(t, groups)
			if len(groups) != 1 {
				t.Fatalf("%d groups", len(groups))
			}
			g := groups[0]
			if g.State != tc.state || !strings.Contains(g.Note, tc.note) || tc.note == "" && g.Note != "" {
				t.Errorf("state %q, note %q", g.State, g.Note)
			}
			if got := pwRows(g); got != tc.rows {
				t.Errorf("accounts:\n%s\nwant:\n%s", got, tc.rows)
			}
			for _, a := range g.Accounts {
				if want, ok := tc.uses[a.User]; ok && a.Use != want {
					t.Errorf("use of %s: %q, want %q", a.User, a.Use, want)
				}
			}
			for user, want := range tc.commands {
				if got := pwCommand(g, user); got != want {
					t.Errorf("command of %s:\n%s\nwant:\n%s", user, got, want)
				}
			}
		})
	}
}

func TestStackClusterPasswordsEverest(t *testing.T) {
	x := pwFrame("everest", k3dConfig{Namespace: "everest", EverestUser: "admin", EverestHostPort: 18080})
	x.Recorded.EverestPassword = "sample-everest-1"
	dbs := pwList(
		pwCR("everest", "shop", map[string]any{"engine": map[string]any{"type": "pxc"}, "proxy": map[string]any{"type": "proxysql"}}),
		pwCR("everest", "docs", map[string]any{"engine": map[string]any{"type": "psmdb", "userSecretsName": "everest-secrets-docs"}}),
		pwCR("team", "books", map[string]any{"engine": map[string]any{"type": "postgresql"}}),
		pwCR("team", "young", map[string]any{"engine": map[string]any{"type": "pxc"}}))
	groups := x.read(context.Background(), pwAnswers(map[string]string{
		"get databaseclusters.everest.percona.com -A": dbs,
		"-n everest get secrets,pods": pwList(
			pwSecret("everest-secrets-shop", nil, map[string]string{"root": "sample-root-41", "proxyadmin": "sample-proxy-42"}),
			pwSecret("everest-secrets-docs", nil, map[string]string{"MONGODB_DATABASE_ADMIN_USER": "databaseAdmin", "MONGODB_DATABASE_ADMIN_PASSWORD": "sample-dba-43"}),
			pwSecret("everest-secrets-gone", nil, map[string]string{"root": "sample-gone-44"})),
		"-n team get secrets,pods": pwList(pwSecret("everest-secrets-books", nil, map[string]string{"password": "sample-pg-45"})),
	}))
	pwCheck(t, groups)
	want := []struct{ name, state, rows string }{
		{"lab", stackPwReady, "admin=sample-everest-1 0"},
		{"shop", stackPwReady, "root=sample-root-41\nproxyadmin=sample-proxy-42"},
		{"docs", stackPwReady, "databaseAdmin=sample-dba-43"},
		{"books", stackPwReady, "postgres=sample-pg-45"},
		{"young", stackPwError, ""},
	}
	if len(groups) != len(want) {
		t.Fatalf("%d groups, want %d", len(groups), len(want))
	}
	for i, w := range want {
		if g := groups[i]; g.Name != w.name || g.State != w.state || pwRows(g) != w.rows {
			t.Errorf("group %d: %s %s %q (%s)", i, g.Name, g.State, pwRows(g), g.Note)
		}
	}
	if groups[0].Accounts[0].Link != "http://localhost:18080/" {
		t.Errorf("link %q", groups[0].Accounts[0].Link)
	}
	none := x.read(context.Background(), pwAnswers(map[string]string{"get databaseclusters": pwList()}))
	if len(none) != 1 || none[0].State != stackPwReady || none[0].Note == "" || len(none[0].Accounts) != 1 {
		t.Errorf("no database yet: %+v", none)
	}
}

// Whatever went wrong, the note is DBCanvas's own sentence: what kubectl printed can hold Secrets.
func TestStackClusterPasswordsFailuresKeepSecretsOut(t *testing.T) {
	const leak = "sample-leak-77"
	expired, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	for name, tc := range map[string]struct {
		ctx  context.Context
		run  stackPwKubectl
		note string
	}{
		"timeout": {expired, func(ctx context.Context, _ ...string) (string, string, int, error) { return leak, leak, 0, ctx.Err() }, "10 seconds"},
		"stopped container": {context.Background(), func(context.Context, ...string) (string, string, int, error) {
			return "", "", 0, errors.New(leak)
		}, "could not be reached"},
		"kubectl error": {context.Background(), func(context.Context, ...string) (string, string, int, error) { return leak, leak, 1, nil }, "could not read"},
		"API server down": {context.Background(), func(context.Context, ...string) (string, string, int, error) {
			return "", "connection refused " + leak, 1, nil
		}, "API server"},
		"cut short": {context.Background(), func(context.Context, ...string) (string, string, int, error) {
			return `{"items":[{"data":"` + leak, "", 0, nil
		}, "could not be read"},
	} {
		for _, op := range []string{"pxc", "everest"} {
			x := pwFrame(op, k3dConfig{Namespace: "db", ClusterName: "c1"})
			if op == "everest" {
				x.Recorded.EverestPassword = "sample-everest-1"
			}
			groups := x.read(tc.ctx, tc.run)
			pwCheck(t, groups)
			b, _ := json.Marshal(groups)
			if strings.Contains(string(b), leak) {
				t.Errorf("%s/%s: the answer quotes kubectl: %s", op, name, b)
			}
			if len(groups) != 1 || groups[0].State != stackPwError || !strings.Contains(groups[0].Note, tc.note) {
				t.Fatalf("%s/%s: %+v", op, name, groups)
			}
			if want := map[string]int{"pxc": 0, "everest": 1}[op]; len(groups[0].Accounts) != want {
				t.Errorf("%s/%s: %d recorded accounts, want %d", op, name, len(groups[0].Accounts), want)
			}
		}
	}
}

func TestStackPasswordClustersListing(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := &App{store: store}
	design := `{"nodes":[
		{"id":"a2","type":"k3d","label":"k-02","frameId":"run"},{"id":"a1","type":"k3d","label":"k-01","frameId":"run"},
		{"id":"b1","type":"k3d","label":"k-03","frameId":"new"},{"id":"c1","type":"k3d","label":"k-04","frameId":"off"},
		{"id":"d1","type":"k3d","label":"k-05","frameId":"bare"},
		{"id":"e2","type":"kubeadm","label":"kube-02","frameId":"adm"},{"id":"e1","type":"kubeadm","label":"kube-01","frameId":"adm"}],
	"frames":[{"id":"run","type":"k3d","label":"run","k3dOperator":"pxc"},{"id":"new","type":"k3d","label":"new","k3dOperator":"pg"},
		{"id":"off","type":"k3d","label":"off","k3dOperator":"everest"},{"id":"bare","type":"k3d","label":"bare"},
		{"id":"adm","type":"kubeadm","label":"adm"},{"id":"other","type":"pxc","label":"other"}]}`
	st, err := store.CreateStack("s", "2h", nil, []byte(design))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []Deployment{
		{NodeID: "a1", ContainerID: "c-a1", State: DeployRunning, Config: []byte(`{"role":"agent","operator":"pxc"}`)},
		{NodeID: "a2", ContainerID: "c-a2", State: DeployRunning, Config: []byte(`{"role":"server","operator":"pxc"}`)},
		{NodeID: "c1", ContainerID: "c-c1", State: DeployStopped, Config: []byte(`{"role":"server","operator":"everest"}`), Secrets: []byte(`{"everestPassword":"sample-everest-1"}`)},
		{NodeID: "d1", ContainerID: "c-d1", State: DeployRunning, Config: []byte(`{"role":"server"}`)},
		{NodeID: "e1", ContainerID: "c-e1", State: DeployRunning, Config: []byte(`{"role":"control-plane"}`)},
		{NodeID: "e2", ContainerID: "c-e2", State: DeployRunning, Config: []byte(`{"role":"worker"}`)},
	} {
		d.StackID = st.ID
		if err := store.UpsertDeployment(d); err != nil {
			t.Fatal(err)
		}
	}
	groups := app.stackPasswordClusters(st)
	pwCheck(t, groups)
	want := []struct{ frame, state, nodes, note string }{
		{"run", stackPwCluster, "a2,a1", ""},
		{"new", stackPwUndeployed, "b1", "after it is deployed"},
		{"off", stackPwCluster, "c1", ""},
		{"bare", stackPwReady, "d1", "Secrets & configs"},
		{"adm", stackPwReady, "e1,e2", "by hand"},
	}
	if len(groups) != len(want) {
		t.Fatalf("%d groups, want %d", len(groups), len(want))
	}
	for i, w := range want {
		g := groups[i]
		if g.FrameID != w.frame || g.State != w.state || strings.Join(g.NodeIDs, ",") != w.nodes || !strings.Contains(g.Note, w.note) || len(g.Accounts) != 0 {
			t.Errorf("group %d: %+v", i, g)
		}
	}

	// A cluster that is not running is answered without asking it, with what was recorded.
	off, found := app.stackClusterPasswords(context.Background(), st, "off")
	if !found || len(off) != 1 || off[0].State != stackPwError || pwRows(off[0]) != "admin=sample-everest-1 0" || off[0].ID != groups[2].ID {
		t.Errorf("a stopped cluster: %v %+v", found, off)
	}
	if g, found := app.stackClusterPasswords(context.Background(), st, "new"); !found || g[0].State != stackPwUndeployed {
		t.Errorf("a cluster not deployed: %v %+v", found, g)
	}
	for _, id := range []string{"other", "nothing"} {
		if _, found := app.stackClusterPasswords(context.Background(), st, id); found {
			t.Errorf("%s is not a Kubernetes cluster", id)
		}
	}
}
