package main

// Database Explorer — Across members: a proxy's users against the servers' accounts, and which
// hostgroup and rule of ProxySQL took a statement.
//
// ProxySQL and PgBouncer sign clients in themselves, from a list of their own, and then sign in to
// the server. An account that is missing on one side, or has another password there, is refused in a
// way that points at the wrong place. The lists are read through each proxy's admin interface inside
// its container. Passwords are compared here and thrown away; what leaves is "the same" or "another".

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------- the proxies

// dexProxy is a proxy in front of a cluster, with how to ask its admin interface.
type dexProxy struct {
	id, label, kind string // kind: proxysql | proxysql-pg | pgbouncer
	container       string
	port            int
	user, pass      string

	pod *k8sEndpoint // the proxy is a pod of an operator, reached with kubectl exec
	ip  string       // … its address, "" when it is not ready
}

// dexProxiesOf are the proxies that keep a list of users and stand in front of c.
func (a *App) dexProxiesOf(ctx context.Context, st Stack, c dexCluster) []dexProxy {
	if c.pods != nil {
		pods, err := a.dexPods(ctx, c.pods.ServerID, c.pods.Namespace)
		if err != nil {
			return nil // and then there are no members either, which says why
		}
		return dexPodProxies(*c.pods, pods)
	}
	doc := buildDoc(st)
	var out []dexProxy
	for _, n := range doc.Nodes {
		if n.Type == "aio" && strings.HasPrefix(c.design, n.ID+aioTargetSep) {
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil {
				out = append(out, dexAIOProxies(n, dep, c.design)...)
			}
			continue
		}
		if n.Type != "proxysql" && n.Type != "pgbouncer" {
			continue
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			continue
		}
		p := dexProxy{id: n.ID, label: n.Label, kind: n.Type, container: dep.ContainerID}
		front := ""
		if n.Type == "proxysql" {
			var sec proxysqlSecrets
			_ = json.Unmarshal(dep.Secrets, &sec)
			p.user, p.pass, p.port = firstNonEmpty(sec.AdminUser, "admin"), firstNonEmpty(sec.AdminPassword, proxysqlAdminPassword()), proxysqlAdminPort
			if f, _, ok := backendFrameForProxySQL(doc, n.ID); ok {
				front = f.ID
			} else if _, f, one, ok := proxysqlPGBackend(doc, n.ID); ok {
				p.kind, p.port, front = "proxysql-pg", proxysqlPGAdminPort, firstNonEmpty(f.ID, one.ID)
			}
		} else {
			var sec pgSecrets
			_ = json.Unmarshal(dep.Secrets, &sec)
			p.user, p.pass, p.port = firstNonEmpty(sec.SuperUser, "postgres"), sec.SuperPassword, pgBouncerPort
			if _, f, one, ok := pgBouncerBackend(doc, n.ID); ok {
				front = firstNonEmpty(f.ID, one.ID)
			}
		}
		if front != "" && front == c.design {
			out = append(out, p)
		}
	}
	return out
}

// dexPodProxies are the proxies an operator runs in front of its cluster.
func dexPodProxies(e k8sEndpoint, pods []dexPod) []dexProxy {
	var out []dexProxy
	for _, p := range pods {
		kind := dexPodProxy(e.Engine, e.CRName, p.Metadata.Labels)
		if kind == "" {
			continue
		}
		at := e
		at.Pod, at.Container = p.Metadata.Name, k8sClientContainer(p.k8sTargetPod, e.Engine)
		x := dexProxy{id: e.FrameID, label: p.Metadata.Name, kind: kind, pod: &at}
		if kind == "proxysql" {
			x.port, x.user = proxysqlAdminPort, "proxyadmin"
		}
		if p.ready() {
			x.ip = p.Status.PodIP
		}
		out = append(out, x)
	}
	return out
}

// dexPodExecStub replaces the exec into a pod in tests.
var dexPodExecStub func(e k8sEndpoint, script, input string) (ExecResult, error)

// dexPodRun runs a script in a proxy's pod. A password goes on its first line of input, where no list
// of processes shows it.
func (a *App) dexPodRun(ctx context.Context, p dexProxy, script, input string) (ExecResult, error) {
	if p.ip == "" {
		return ExecResult{}, fmt.Errorf("its pod is not ready")
	}
	if dexPodExecStub != nil {
		return dexPodExecStub(*p.pod, script, input)
	}
	return dexK8sExec{eng: a.docker, id: p.pod.ServerID, ep: *p.pod}.run(ctx, []string{"sh", "-c", script}, nil, []byte(input))
}

// dexPodAdminSQL is ProxySQL's admin interface inside an operator's pod, the statements on its input.
const dexPodAdminSQL = `IFS= read -r MYSQL_PWD; export MYSQL_PWD
exec mysql --no-defaults -uproxyadmin -h127.0.0.1 -P6032 --protocol=tcp -N -B`

// dexPodPoolerFiles are where the PostgreSQL operators keep PgBouncer's configuration.
const dexPodPoolerFiles = "/etc/pgbouncer/~postgres-operator.ini /controller/configs/pgbouncer.ini /etc/pgbouncer/pgbouncer.ini"

// dexAIOProxies are the ProxySQL instances of an All-in-One node in front of one of its clusters.
func dexAIOProxies(n designNode, dep Deployment, design string) []dexProxy {
	var sec pxcSecrets
	_ = json.Unmarshal(dep.Secrets, &sec)
	var out []dexProxy
	for _, in := range n.AIOInstances {
		back := aioInstanceByID(n.AIOInstances, in.BackendInstance)
		if in.Kind != "proxysql" || back == nil || aioJoinTarget(n.ID, back.Name) != design {
			continue
		}
		for _, m := range aioRuntimeInstances(dep) {
			if m.Ready && m.Kind == "proxysql" && (m.Inst == in.Name || m.Group == in.Name) {
				out = append(out, dexProxy{id: n.ID, label: m.Inst, kind: "proxysql", container: dep.ContainerID, port: m.Ports.Admin, user: sec.ClusterUser, pass: sec.ClusterPassword})
			}
		}
	}
	return out
}

// dexProxyAsk runs SQL on ProxySQL's admin interface and returns its cells.
func (a *App) dexProxyAsk(ctx context.Context, stack int64, p dexProxy, sql string) ([][]string, error) {
	argv := []string{"mysql", "--no-defaults", "-u" + p.user, "-h127.0.0.1", "-P" + strconv.Itoa(p.port), "--protocol=tcp", "-N", "-B"}
	env := []string{"MYSQL_PWD=" + p.pass}
	if p.kind == "proxysql-pg" {
		argv = []string{"psql", "-h", "127.0.0.1", "-p", strconv.Itoa(p.port), "-U", p.user, "-d", "admin", "-Atqw", "-F", "\t"}
		env = []string{"PGPASSWORD=" + p.pass}
	}
	var res ExecResult
	if p.pod != nil {
		pass, ok := p.pass, p.pass != ""
		if !ok {
			pass, ok = a.k8sSecretKey(withEngine(ctx, a.docker), p.pod.ServerID, p.pod.Namespace, p.pod.CRName+"-secrets", "proxyadmin")
		}
		if !ok {
			return nil, fmt.Errorf("the operator's Secret holds no password for the admin interface")
		}
		var err error
		if res, err = a.dexPodRun(ctx, p, dexPodAdminSQL, pass+"\n"+sql+"\n"); err != nil {
			return nil, err
		}
	} else {
		eng, err := a.dexEngineOf(stack, p.container)
		if err != nil {
			return nil, err
		}
		if res, err = eng.ExecInput(ctx, p.container, "", argv, env, []byte(sql+"\n")); err != nil {
			return nil, err
		}
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("the admin interface refused: %s", lastLines(strings.TrimSpace(res.Stderr), 200))
	}
	var out [][]string
	for _, ln := range strings.Split(strings.TrimRight(res.Stdout, "\n"), "\n") {
		if ln == "" {
			continue
		}
		cells := strings.Split(ln, "\t")
		for i := range cells {
			if p.kind == "proxysql" {
				cells[i] = strings.NewReplacer(`\t`, "\t", `\n`, "\n", `\\`, `\`).Replace(cells[i])
			}
		}
		out = append(out, cells)
	}
	return out, nil
}

// ---------------------------------------------------------------- the users

// dexProxyUser is one user of a proxy's list.
type dexProxyUser struct {
	name     string
	says     string // what the page shows of it
	secret   string // as the proxy keeps it, never shown
	problems []string
}

// dexProxyList is a proxy's users. looksUp says it asks the server for the ones it does not list.
type dexProxyList struct {
	users   []dexProxyUser
	looksUp bool
	addr    string // the proxy's address on the stack's network, as the servers see it
}

func (l dexProxyList) find(name string) (dexProxyUser, bool) {
	for _, u := range l.users {
		if u.name == name {
			return u, true
		}
	}
	return dexProxyUser{}, false
}

// dexProxySQLUsersSQL asks for the list as kept, the list in force, the hostgroups with a server that
// takes traffic, and the monitor's account, each row led by what it is.
func dexProxySQLUsersSQL(proto string) string {
	return strings.ReplaceAll(`SELECT 'kept', username, coalesce(password, ''), default_hostgroup, active FROM {p}_users;
SELECT 'live', username, coalesce(password, ''), default_hostgroup, active FROM runtime_{p}_users;
SELECT 'group', hostgroup_id, count(*) FROM runtime_{p}_servers WHERE status = 'ONLINE' GROUP BY hostgroup_id;
SELECT 'var', variable_name, coalesce(variable_value, '') FROM global_variables WHERE variable_name IN ('{p}-monitor_username', '{p}-monitor_password');`, "{p}", proto)
}

func dexProxySQLUsers(rows [][]string, proto string) dexProxyList {
	type row struct{ pass, group, active string }
	kept, live := map[string]row{}, map[string]row{}
	groups, vars := map[string]bool{}, map[string]string{}
	var names []string
	for _, r := range rows {
		switch {
		case len(r) >= 5 && (r[0] == "kept" || r[0] == "live"):
			m := kept
			if r[0] == "live" {
				m = live
			}
			if !slices.Contains(names, r[1]) {
				names = append(names, r[1])
			}
			m[r[1]] = row{r[2], r[3], r[4]}
		case len(r) >= 2 && r[0] == "group":
			groups[r[1]] = true
		case len(r) >= 3 && r[0] == "var":
			_, k, _ := strings.Cut(r[1], "-")
			vars[k] = r[2]
		}
	}
	sort.Strings(names)
	var out dexProxyList
	for _, n := range names {
		k, isKept := kept[n]
		l, isLive := live[n]
		x := l
		if !isLive {
			x = k
		}
		u := dexProxyUser{name: n, says: "hostgroup " + x.group, secret: x.pass}
		if isKept && k.pass != "" {
			u.secret = k.pass // the list in force has it hashed
		}
		switch {
		case !isLive && k.active == "1":
			u.problems = append(u.problems, "in the configuration and not loaded: LOAD "+strings.ToUpper(proto)+" USERS TO RUNTIME puts it in force")
		case !isKept:
			u.problems = append(u.problems, "in force and taken out of the configuration")
		case isLive && k.group != l.group:
			u.problems = append(u.problems, "the configuration has hostgroup "+k.group+", not loaded")
		}
		if x.active == "0" {
			u.problems = append(u.problems, "not active, so a client that uses it is refused")
		}
		if isLive && !groups[l.group] {
			u.problems = append(u.problems, "no server is online in hostgroup "+l.group+", so its statements have nowhere to go")
		}
		out.users = append(out.users, u)
	}
	if n := vars["monitor_username"]; n != "" {
		if i := slices.IndexFunc(out.users, func(u dexProxyUser) bool { return u.name == n }); i >= 0 {
			out.users[i].says += ", and the monitor's"
		} else {
			out.users = append(out.users, dexProxyUser{name: n, says: "the monitor's: health checks sign in with it", secret: vars["monitor_password"]})
		}
	}
	return out
}

// dexPgBouncerUsersScript reads the user file and, where the console answers, SHOW USERS. INI names
// the configuration files, of which those that exist are read.
const dexPgBouncerUsersScript = `INI="${INI:-/etc/pgbouncer/pgbouncer.ini}"
get() { cat $INI 2>/dev/null | sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*//p" | tail -n 1; }
[ -n "$(cat $INI 2>/dev/null)" ] || { echo '##NONE'; exit 0; }
printf '##CONF\t%s\t%s\n' "$(get auth_type)" "$(get auth_query)"
F=$(get auth_file); printf '##FILE\n'; [ -n "$F" ] && cat "$F" 2>/dev/null
printf '\n##USERS\n'
if [ -z "$PW" ] && [ -r /etc/pgbouncer/backend.env ]; then . /etc/pgbouncer/backend.env; U="$PGUSER"; PW="$PGPASSWORD"; fi
export PGPASSWORD="$PW"
P=$(get listen_port); P=${P:-6432}; S=$(get unix_socket_dir); S=${S:-/var/run/pgbouncer}
ask() { psql -w "$@" -p "$P" -XAt -F '	' pgbouncer -c 'SHOW USERS' 2>/dev/null </dev/null; }
ask -h 127.0.0.1 -U "$U" || ask -h "$S" -U "$U" || ask -h "$S" -U pgbouncer
exit 0`

var dexUserlistRe = regexp.MustCompile(`"((?:[^"]|"")*)"\s+"((?:[^"]|"")*)"`)

func dexPgBouncerUsers(out string) dexProxyList {
	var l dexProxyList
	part, authType := "", ""
	add := func(name, says, secret string) {
		if _, ok := l.find(name); !ok && name != "" && name != "pgbouncer" {
			l.users = append(l.users, dexProxyUser{name: name, says: says, secret: secret})
		}
	}
	for _, ln := range strings.Split(out, "\n") {
		if f := strings.Split(ln, "\t"); f[0] == "##CONF" && len(f) > 2 {
			authType, l.looksUp = f[1], strings.TrimSpace(f[2]) != ""
			continue
		}
		if ln == "##FILE" || ln == "##USERS" {
			part = ln
			continue
		}
		if part == "##FILE" {
			if m := dexUserlistRe.FindStringSubmatch(ln); m != nil && !strings.HasPrefix(strings.TrimSpace(ln), ";") {
				un := func(s string) string { return strings.ReplaceAll(s, `""`, `"`) }
				add(un(m[1]), "in the user file", un(m[2]))
			}
		} else if part == "##USERS" && ln != "" {
			name, _, _ := strings.Cut(ln, "\t")
			add(name, "looked up on the server", "")
		}
	}
	if authType == "cert" {
		l.looksUp = false // a verifier from the server cannot sign in to it
	}
	return l
}

func (a *App) dexProxyListOf(ctx context.Context, st Stack, p dexProxy) (dexProxyList, error) {
	var l dexProxyList
	var eng Engine
	if p.pod == nil {
		var err error
		if eng, err = a.dexEngineOf(st.ID, p.container); err != nil {
			return l, err
		}
	}
	if p.kind == "pgbouncer" {
		var res ExecResult
		var err error
		if p.pod != nil {
			// Its console takes no account of the operator's, so what is read is the files.
			res, err = a.dexPodRun(ctx, p, "INI='"+dexPodPoolerFiles+"'\n"+dexPgBouncerUsersScript, "")
		} else {
			res, err = eng.Exec(ctx, p.container, []string{"sh", "-c", dexPgBouncerUsersScript}, []string{"U=" + p.user, "PW=" + p.pass})
		}
		if err != nil {
			return l, err
		}
		if res.Code != 0 {
			return l, fmt.Errorf("its configuration could not be read: %s", lastLines(strings.TrimSpace(res.Stderr), 200))
		}
		if strings.HasPrefix(res.Stdout, "##NONE") {
			return l, fmt.Errorf("its configuration file was not found")
		}
		l = dexPgBouncerUsers(res.Stdout)
	} else {
		proto := "mysql"
		if p.kind == "proxysql-pg" {
			proto = "pgsql"
		}
		rows, err := a.dexProxyAsk(ctx, st.ID, p, dexProxySQLUsersSQL(proto))
		if err != nil {
			return l, err
		}
		l = dexProxySQLUsers(rows, proto)
	}
	if p.pod != nil {
		l.addr = p.ip
		return l, nil
	}
	l.addr, _ = eng.ContainerIP(ctx, p.container, networkName(st.ID))
	return l, nil
}

// dexServerAccount is one account of a server, with its password as the server keeps it.
type dexServerAccount struct {
	name, host, plugin, secret string
	locked, login, system      bool
}

func dexServerAccounts(ctx context.Context, ad dexAdapter, engine string) ([]dexServerAccount, error) {
	var out []dexServerAccount
	if engine == dexPostgres {
		_, rows, err := dexReadText(ctx, ad, "", "SELECT rolname, coalesce(rolpassword, ''), rolcanlogin::text, (rolvaliduntil < now())::text FROM pg_authid WHERE rolname !~ '^pg_' ORDER BY 1")
		for _, r := range rows {
			out = append(out, dexServerAccount{name: dexText(r[0]), secret: dexText(r[1]), login: strings.HasPrefix(dexText(r[2]), "t"), locked: strings.HasPrefix(dexText(r[3]), "t")})
		}
		return out, err
	}
	cols, rows, err := dexReadText(ctx, ad, "", "SELECT * FROM mysql.user ORDER BY User, Host")
	for _, r := range rows {
		m := map[string]string{}
		for i, c := range cols {
			m[strings.ToLower(c)] = dexText(r[i])
		}
		s := dexFirst(m, "authentication_string", "password")
		if h, ok := strings.CutPrefix(s, "0x"); ok { // caching_sha2_password's salt is not always text
			if b, err := hex.DecodeString(h); err == nil {
				s = string(b)
			}
		}
		out = append(out, dexServerAccount{name: m["user"], host: m["host"], plugin: m["plugin"], secret: s, login: m["is_role"] != "Y", locked: m["account_locked"] == "Y",
			system: strings.HasPrefix(m["user"], "mysql.") || strings.HasPrefix(m["user"], "mariadb.") || m["user"] == ""})
	}
	return out, err
}

// ---------------------------------------------------------------- is it the same password

const (
	dexPwSame  = "same"
	dexPwOther = "another"
	dexPwCant  = "" // one side has only a hash the other cannot be held against
)

// dexSamePassword holds the password a proxy has against what a server keeps.
func dexSamePassword(engine, user, given, plugin, stored string) string {
	is := func(b bool) string {
		if b {
			return dexPwSame
		}
		return dexPwOther
	}
	switch {
	case given == "" && stored == "":
		return dexPwSame
	case given == stored:
		return dexPwSame
	case stored == "":
		return dexPwOther
	}
	if engine == dexPostgres {
		switch {
		case strings.HasPrefix(given, "SCRAM-SHA-256$") || strings.HasPrefix(given, "md5") && len(given) == 35 && !strings.HasPrefix(stored, "md5"):
			return dexPwCant
		case strings.HasPrefix(given, "md5") && len(given) == 35:
			return dexPwOther
		case strings.HasPrefix(stored, "md5"):
			sum := md5.Sum([]byte(given + user))
			return is(stored == "md5"+hex.EncodeToString(sum[:]))
		}
		return is(dexScramIs(given, stored))
	}
	if given == "" {
		return dexPwOther
	}
	hashed := strings.HasPrefix(given, "*") && len(given) == 41
	switch {
	case strings.HasPrefix(given, "$A$"):
		return dexPwCant // the same password with another salt
	case strings.HasPrefix(stored, "*") && len(stored) == 41:
		if hashed {
			return is(strings.EqualFold(given, stored))
		}
		one := sha1.Sum([]byte(given))
		two := sha1.Sum(one[:])
		return is(strings.EqualFold("*"+hex.EncodeToString(two[:]), stored))
	case strings.HasPrefix(stored, "$A$") && len(stored) > 27 && !hashed:
		rounds, err := strconv.ParseInt(stored[3:6], 16, 32)
		if err != nil || rounds == 0 {
			return dexPwCant
		}
		return is(dexSHA256Crypt([]byte(given), []byte(stored[7:27]), int(rounds)*1000) == stored[27:])
	}
	return dexPwCant
}

// dexScramIs checks a password against PostgreSQL's verifier, SCRAM-SHA-256$<rounds>:<salt>$<stored>:<server>.
func dexScramIs(pass, verifier string) bool {
	f := strings.Split(verifier, "$")
	if len(f) != 3 || f[0] != "SCRAM-SHA-256" {
		return false
	}
	n, salt64, _ := strings.Cut(f[1], ":")
	want, _, _ := strings.Cut(f[2], ":")
	rounds, e1 := strconv.Atoi(n)
	salt, e2 := base64.StdEncoding.DecodeString(salt64)
	if e1 != nil || e2 != nil || rounds < 1 {
		return false
	}
	salted, err := pbkdf2.Key(sha256.New, pass, salt, rounds, 32)
	if err != nil {
		return false
	}
	h := hmac.New(sha256.New, salted)
	h.Write([]byte("Client Key"))
	stored := sha256.Sum256(h.Sum(nil))
	return base64.StdEncoding.EncodeToString(stored[:]) == want
}

// dexSHA256Crypt is the SHA-256 crypt that caching_sha2_password stores (Drepper's algorithm).
func dexSHA256Crypt(pw, salt []byte, rounds int) string {
	fill := func(src []byte, n int) []byte {
		out := make([]byte, 0, n)
		for len(out) < n {
			out = append(out, src[:min(len(src), n-len(out))]...)
		}
		return out
	}
	b := sha256.New()
	b.Write(pw)
	b.Write(salt)
	b.Write(pw)
	bs := b.Sum(nil)
	h := sha256.New()
	h.Write(pw)
	h.Write(salt)
	h.Write(fill(bs, len(pw)))
	for n := len(pw); n > 0; n >>= 1 {
		if n&1 != 0 {
			h.Write(bs)
		} else {
			h.Write(pw)
		}
	}
	as := h.Sum(nil)
	dp := sha256.New()
	for range pw {
		dp.Write(pw)
	}
	p := fill(dp.Sum(nil), len(pw))
	ds := sha256.New()
	for i := 0; i < 16+int(as[0]); i++ {
		ds.Write(salt)
	}
	s := fill(ds.Sum(nil), len(salt))
	for i := 0; i < rounds; i++ {
		c := sha256.New()
		if i%2 != 0 {
			c.Write(p)
		} else {
			c.Write(as)
		}
		if i%3 != 0 {
			c.Write(s)
		}
		if i%7 != 0 {
			c.Write(p)
		}
		if i%2 != 0 {
			c.Write(as)
		} else {
			c.Write(p)
		}
		as = c.Sum(nil)
	}
	const abc = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var out strings.Builder
	put := func(a, b, c byte, n int) {
		w := uint(a)<<16 | uint(b)<<8 | uint(c)
		for ; n > 0; n-- {
			out.WriteByte(abc[w&63])
			w >>= 6
		}
	}
	for _, t := range [][3]int{{0, 10, 20}, {21, 1, 11}, {12, 22, 2}, {3, 13, 23}, {24, 4, 14}, {15, 25, 5}, {6, 16, 26}, {27, 7, 17}, {18, 28, 8}, {9, 19, 29}} {
		put(as[t[0]], as[t[1]], as[t[2]], 4)
	}
	put(0, as[31], as[30], 3)
	return out.String()
}

// ---------------------------------------------------------------- side by side

// dexHostAdmits says whether a MySQL account's host part lets an address in.
func dexHostAdmits(host, addr, fqdn string) bool {
	if host == "" || host == "%" || strings.Contains(host, "/") || addr == "" {
		return true // everybody, or a network this does not work out
	}
	re := "(?i)^" + strings.NewReplacer("%", ".*", "_", ".").Replace(regexp.QuoteMeta(host)) + "$"
	ok, err := regexp.MatchString(re, addr)
	if by, e2 := regexp.MatchString(re, fqdn); by || err != nil || e2 != nil {
		return true
	}
	return ok
}

// dexProxyTable lines a proxy's users up with the servers' accounts: the proxies' columns first.
func dexProxyTable(engine string, proxies []dexProxy, lists []dexProxyList, perr []*dexError, servers []dexMember, accounts [][]dexServerAccount) []dexRow {
	n := len(proxies) + len(servers)
	var names []string
	for _, l := range lists {
		for _, u := range l.users {
			names = append(names, u.name)
		}
	}
	for _, as := range accounts {
		for _, x := range as {
			if !x.system && x.login {
				names = append(names, x.name)
			}
		}
	}
	sort.Strings(names)
	rows := []dexRow{}
	for _, name := range slices.Compact(names) {
		r := dexRow{Name: name, Cells: make([]*string, n), Notes: map[int]string{}}
		set := func(i int, v string) { r.Cells[i] = &v }
		listed := false
		for i, l := range lists {
			if u, ok := l.find(name); ok {
				listed = true
				set(i, u.says)
				if len(u.problems) > 0 {
					r.Notes[i] = strings.Join(u.problems, "; ")
				}
			} else if l.looksUp {
				listed = true
				set(i, "not listed: looked up on the server")
			}
		}
		for j, as := range accounts {
			i := len(proxies) + j
			if servers[j].Error != nil {
				continue
			}
			var mine []dexServerAccount
			for _, x := range as {
				if x.name == name && x.login {
					mine = append(mine, x)
				}
			}
			if len(mine) == 0 {
				if listed && !strings.HasSuffix(name, "pgbounceradmin") { // an operator's name for PgBouncer's own administrator
					r.Notes[i] = "not on this server, which refuses the proxy when it signs in with it"
				}
				continue
			}
			var hosts, notes, untold []string
			for _, x := range mine {
				hosts = append(hosts, firstNonEmpty(x.host, "may sign in"))
			}
			set(i, strings.Join(hosts, ", "))
			for k, l := range lists {
				u, ok := l.find(name)
				if !ok || perr[k] != nil || u.says == "looked up on the server" {
					continue
				}
				who := proxies[k].label
				var admitted []dexServerAccount
				for _, x := range mine {
					if dexHostAdmits(x.host, l.addr, who) {
						admitted = append(admitted, x)
					}
				}
				if len(admitted) == 0 {
					notes = append(notes, "no entry for this account lets in "+who+" ("+l.addr+")")
					continue
				}
				verdict := dexPwOther
				locked := true
				for _, x := range admitted {
					if v := dexSamePassword(engine, name, u.secret, x.plugin, x.secret); v == dexPwSame || v == dexPwCant && verdict != dexPwSame {
						verdict = v
					}
					locked = locked && x.locked
				}
				switch {
				case verdict == dexPwOther:
					notes = append(notes, "another password than "+who+" has")
				case locked:
					notes = append(notes, "locked or expired")
				case verdict == dexPwCant:
					untold = append(untold, who)
				}
			}
			if len(untold) > 0 {
				set(i, *r.Cells[i]+" (whether the password is the one in "+strings.Join(untold, ", ")+" cannot be told)")
			}
			if len(notes) > 0 {
				r.Notes[i] = strings.Join(notes, "; ")
			}
		}
		if listed && strings.HasSuffix(name, "pgbounceradmin") && len(r.Notes) == 0 {
			r.Differs, r.Expected = true, "PgBouncer's own administrator, who signs in to PgBouncer and to no server"
		} else if len(r.Notes) > 0 {
			r.Differs = true
			for i := range r.Notes {
				r.Odd = append(r.Odd, i)
			}
			sort.Ints(r.Odd)
		} else if !listed && !slices.ContainsFunc(perr, func(e *dexError) bool { return e != nil }) {
			r.Differs, r.Expected = true, "not in the proxy's list, so a client cannot use it there"
		}
		rows = append(rows, r)
	}
	return rows
}

// GET /api/dbexplorer/connections/{cid}/members/proxyusers
func (a *App) handleDexMembersProxyUsers(w http.ResponseWriter, r *http.Request) {
	a.dexMembersTable(w, r, 60, func(ctx context.Context, c dexCluster) (dexTable, error) {
		ref, _ := dexParseID(c.Members[0].ID)
		st, err := a.store.GetStack(ref.StackID)
		if err != nil {
			return dexTable{}, err
		}
		proxies := a.dexProxiesOf(ctx, st, c)
		if len(proxies) == 0 {
			return dexTable{}, fmt.Errorf("no ProxySQL or PgBouncer stands in front of these servers")
		}
		c.dataMembers()
		lists, perr := make([]dexProxyList, len(proxies)), make([]*dexError, len(proxies))
		cols := []dexMember{}
		note := "Each proxy signs a client in from its own list and then signs in to the server. Passwords are compared, not shown."
		for i, p := range proxies {
			l, err := a.dexProxyListOf(ctx, st, p)
			if err != nil {
				perr[i] = dexAsDexError(c.Engine, err)
				note += " The users of " + p.label + " are not read: " + strings.TrimSuffix(perr[i].Error(), ".") + "."
			}
			lists[i] = l
			cols = append(cols, dexMember{Label: p.label, NodeID: p.id, Proxy: true, Error: perr[i]})
		}
		accounts := make([][]dexServerAccount, len(c.Members))
		fan := dexFan(ctx, a, c.Members, 20*time.Second, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) ([]dexServerAccount, error) {
			return dexServerAccounts(ctx, ad, t.Conn.Engine)
		})
		for i, f := range fan {
			c.Members[i].Error, accounts[i] = f.Err, f.Val
		}
		t := dexTable{Rows: dexProxyTable(c.Engine, proxies, lists, perr, c.Members, accounts), SpreadMs: dexSpread(fan),
			Note: note}
		c.Members = append(cols, c.Members...)
		t.Cluster = c
		return t, nil
	})
}

// ---------------------------------------------------------------- which rule took a statement

// dexProxyRule is one of ProxySQL's query rules, as far as it decides where a statement goes.
type dexProxyRule struct {
	id, user, schema, flagIn, digest, pattern string
	negate                                    bool
	mods, group, apply, flagOut               string
}

const dexProxyWhoSQL = `SELECT 'digest', hostgroup, last_seen, count_star, digest_text FROM stats_mysql_query_digest WHERE username = {user} ORDER BY last_seen DESC LIMIT 200;
SELECT 'rule', rule_id, coalesce(username, ''), coalesce(schemaname, ''), flagIN, coalesce(match_digest, ''), coalesce(match_pattern, ''), negate_match_pattern, coalesce(re_modifiers, ''), coalesce(destination_hostgroup, ''), apply, coalesce(flagOUT, '') FROM runtime_mysql_query_rules WHERE active = 1 ORDER BY rule_id;
SELECT 'server', hostgroup_id, hostname, port FROM runtime_mysql_servers WHERE status = 'ONLINE';`

var (
	dexWordRe = regexp.MustCompile(`[A-Za-z_][\w$]*`)
	// A string, or a comment: whichever starts first, since each can hold the other's marks.
	dexStringOrCommentRe = regexp.MustCompile(`'(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.|"")*"|/\*(?s:.*?)\*/|(?:--\s|#)[^\n]*`)
)

// dexProxyBare is a statement without its comments, and with its strings kept or as question marks.
func dexProxyBare(s string, keep bool) string {
	return dexStringOrCommentRe.ReplaceAllStringFunc(s, func(m string) string {
		switch {
		case m[0] != '\'' && m[0] != '"':
			return " "
		case keep:
			return m
		}
		return "?"
	})
}

// dexDigestWords is a statement as its names and keywords alone: what ProxySQL's digest and the text
// that was sent have in common, however each writes values, spaces and lists.
func dexDigestWords(s string) string {
	return strings.ToLower(strings.Join(dexWordRe.FindAllString(dexProxyBare(s, false), -1), " "))
}

// dexProxyRoute is where ProxySQL sent a statement, and why.
type dexProxyRoute struct {
	Hostgroup string
	Rule      string
	Text      string   // the rule's pattern
	Servers   []string // those online in the hostgroup, as host:port
}

// dexReadProxyRoute reads the admin interface's answer for one statement.
func dexReadProxyRoute(rows [][]string, user, schema, stmt string) (dexProxyRoute, bool) {
	var out dexProxyRoute
	words := dexDigestWords(stmt)
	var rules []dexProxyRule
	servers := map[string][]string{}
	last, tied := int64(-1), false
	for _, r := range rows {
		switch {
		case r[0] == "digest" && len(r) >= 5:
			d := dexDigestWords(r[4])
			if d != words && !(len(r[4]) >= 2000 && strings.HasPrefix(words, d)) {
				continue
			}
			at := dexIntText(r[2])
			if at > last {
				out.Hostgroup, last, tied = r[1], at, false
			} else if at == last && r[1] != out.Hostgroup {
				tied = true // it ran on two hostgroups within the same second
			}
		case r[0] == "rule" && len(r) >= 12:
			rules = append(rules, dexProxyRule{r[1], r[2], r[3], r[4], r[5], r[6], r[7] == "1", r[8], r[9], r[10], r[11]})
		case r[0] == "server" && len(r) >= 4:
			servers[r[1]] = append(servers[r[1]], r[2]+":"+r[3])
		}
	}
	if out.Hostgroup == "" || tied {
		return out, false
	}
	out.Servers = servers[out.Hostgroup]
	if rule, ok := dexWhichRule(rules, user, schema, stmt); ok && rule.group == out.Hostgroup {
		out.Rule, out.Text = rule.id, firstNonEmpty(rule.digest, rule.pattern)
	}
	return out, true
}

// dexWhichRule walks the rules as ProxySQL does and returns the one that chose the hostgroup.
func dexWhichRule(rules []dexProxyRule, user, schema, stmt string) (dexProxyRule, bool) {
	text := strings.TrimSpace(dexProxyBare(stmt, true))
	digest := strings.Join(strings.Fields(dexProxyBare(stmt, false)), " ")
	flag, won, found := "0", dexProxyRule{}, false
	for _, r := range rules {
		if r.flagIn != flag || r.user != "" && r.user != user || r.schema != "" && r.schema != schema {
			continue
		}
		hit := true
		for _, m := range [][2]string{{r.digest, digest}, {r.pattern, text}} {
			if m[0] == "" {
				continue
			}
			pre := ""
			if strings.Contains(strings.ToUpper(r.mods), "CASELESS") {
				pre = "(?i)"
			}
			re, err := regexp.Compile(pre + m[0])
			if err != nil {
				return won, false // a pattern of PCRE's own: which rule took it is not known
			}
			hit = hit && re.MatchString(m[1]) != r.negate
		}
		if !hit {
			continue
		}
		if r.group != "" {
			won, found = r, true
		}
		if r.apply == "1" {
			break
		}
		if r.flagOut != "" {
			flag = r.flagOut
		}
	}
	return won, found
}

// words says it in a sentence.
func (r dexProxyRoute) words(inTx bool) string {
	s := "ProxySQL sent it to hostgroup " + r.Hostgroup
	switch {
	case inTx:
		return s + ", where the open transaction is."
	case r.Rule != "":
		return s + " by rule " + r.Rule + " (" + r.Text + ")."
	}
	return s + ", which no rule chose: it is the account's own, or a rule this cannot read."
}
