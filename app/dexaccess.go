package main

// Database Explorer — users, roles and privileges.
//
// Three questions: who has an account here, what was granted to one of them, and what may each of
// them do on one object. The last is worked out here for MySQL (grants on every level, roles,
// partial revokes) and asked of the server for PostgreSQL (has_table_privilege), MongoDB
// (usersInfo) and Valkey (ACL DRYRUN).
//
// A password hash is never read: the columns that hold one are only compared with empty, and what
// a server puts into a grant or a reply by itself is taken out (dexGrantText, dexVKAccounts).
//
// Run as: a query tab can connect as another account DBCanvas created on the node, by name; the
// password is looked up in the deployment and never leaves the process (dexRunAs).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
)

type dexAccount struct {
	Name   string    `json:"name"`
	Host   string    `json:"host,omitempty"` // MySQL's host, MongoDB's database
	Login  bool      `json:"login"`          // false: a role
	Super  bool      `json:"super,omitempty"`
	Auth   string    `json:"auth,omitempty"`
	Locked bool      `json:"locked,omitempty"`
	NoPass bool      `json:"noPassword,omitempty"`
	Expiry string    `json:"expiry,omitempty"`
	Roles  []string  `json:"roles"`
	Facts  []dexProp `json:"facts,omitempty"`
}

func (a dexAccount) id() string {
	if a.Host == "" {
		return a.Name
	}
	return a.Name + "@" + a.Host
}

// dexAction is something an account may want to do to an object, and the privilege it takes.
type dexAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type dexCan struct {
	Can  bool   `json:"can"`
	Part string `json:"part,omitempty"` // the columns it is limited to
	Why  string `json:"why"`
}

type dexAccessRow struct {
	Account string            `json:"account"`
	Login   bool              `json:"login"`
	Can     map[string]dexCan `json:"can"`
	Note    string            `json:"note,omitempty"`
}

type dexAccessMatrix struct {
	Actions    []dexAction    `json:"actions"`
	Rows       []dexAccessRow `json:"rows"`
	Note       string         `json:"note,omitempty"`
	Statements []string       `json:"statements"`
}

func dexAccessRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/access", Group: gExplorer, Handler: m((*App).handleDexAccess),
			Summary: "The accounts and roles of a server: how each signs in, whether it is locked, and its roles. Password hashes are never read."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/access/grants", Group: gExplorer, Handler: m((*App).handleDexAccessGrants),
			Summary: "What was granted to one account (?account=, and ?host= where the engine has one), as the server lists it."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/access/object", Group: gExplorer, Handler: m((*App).handleDexAccessObject),
			Summary: "What each account may do on one object (?database=&schema=&name=), roles included, and which grant allows it."},
	}
}

// dexAccessErr answers a failure the way the other pages do.
func dexAccessErr(w http.ResponseWriter, engine string, err error) {
	writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(engine, err)})
}

func (a *App) handleDexAccess(w http.ResponseWriter, r *http.Request) {
	a.dexWithConn(w, r, r.PathValue("cid"), 60, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		list, stmts, note, err := dexAccounts(ctx, ad, t.Conn.Engine)
		if err != nil {
			dexAccessErr(w, t.Conn.Engine, err)
			return
		}
		held := []dexHeldAccount{}
		if dexSessionable(t) == "" {
			there := map[string]bool{}
			for _, x := range list {
				there[x.Name] = true
			}
			for _, h := range a.dexHeldAccounts(t) {
				if there[h.Name] || h.Current { // the others were not made on this server
					held = append(held, h)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"accounts": list, "statements": stmts, "note": note, "held": held, "user": t.User})
	})
}

func (a *App) handleDexAccessGrants(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.dexWithConn(w, r, r.PathValue("cid"), 60, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		lines, stmt, err := dexGrants(ctx, ad, t.Conn.Engine, q.Get("account"), q.Get("host"))
		if err != nil {
			dexAccessErr(w, t.Conn.Engine, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"grants": lines, "statement": stmt})
	})
}

func (a *App) handleDexAccessObject(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.dexWithConn(w, r, r.PathValue("cid"), 60, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		ref := dexObjectRef{Database: q.Get("database"), Schema: q.Get("schema"), Name: q.Get("name")}
		mx, err := dexAccessOn(ctx, ad, t.Conn.Engine, ref)
		if err != nil {
			dexAccessErr(w, t.Conn.Engine, err)
			return
		}
		writeJSON(w, http.StatusOK, mx)
	})
}

func dexAccounts(ctx context.Context, ad dexAdapter, engine string) (list []dexAccount, stmts []string, note string, err error) {
	switch engine {
	case dexMySQL:
		my, e := dexMyAccessRead(ctx, ad)
		if e != nil {
			return nil, nil, "", e
		}
		return my.accounts, my.stmts, my.note, nil
	case dexPostgres:
		list, stmt, e := dexPGAccounts(ctx, ad)
		return list, []string{stmt}, "Roles belong to the whole server, not to one database. How a role signs in is decided by pg_hba.conf.", e
	case dexMongoDB:
		list, e := dexMGAccounts(ctx, ad)
		return list, []string{`db.getSiblingDB("admin").runCommand({ usersInfo: { forAllDBs: true } })`}, "", e
	case dexValkey:
		list, e := dexVKAccounts(ctx, ad)
		return list, []string{"ACL USERS", "ACL GETUSER <account>"}, "", e
	}
	return nil, nil, "", fmt.Errorf("accounts are not read on this kind of database")
}

func dexGrants(ctx context.Context, ad dexAdapter, engine, account, host string) ([]string, string, error) {
	switch engine {
	case dexMySQL:
		stmt := "SHOW GRANTS FOR " + dexMyAccount(account, host)
		set, err := dexCheckQuery(ctx, ad, dexQueryRequest{SQL: stmt})
		if err != nil && host == "" { // a MariaDB role has no host
			stmt = "SHOW GRANTS FOR " + dexQuoteLiteral(dexMySQL, account)
			set, err = dexCheckQuery(ctx, ad, dexQueryRequest{SQL: stmt})
		}
		out := []string{}
		for _, r := range set.Rows {
			out = append(out, dexGrantText(dexStr(r[0])))
		}
		return out, stmt, err
	case dexPostgres:
		stmt := strings.ReplaceAll(dexPGGrantsSQL, "{role}", dexQuoteLiteral(dexPostgres, account))
		set, err := dexCheckQuery(ctx, ad, dexQueryRequest{SQL: stmt, Limit: 1000})
		out := []string{}
		for _, r := range set.Rows {
			out = append(out, dexStr(r[0]))
		}
		return out, stmt, err
	case dexMongoDB:
		return dexMGGrants(ctx, ad, account, host)
	case dexValkey:
		list, err := dexVKAccounts(ctx, ad)
		for _, a := range list {
			if a.Name == account {
				out := []string{}
				for _, f := range a.Facts {
					out = append(out, f.Label+": "+f.Value)
				}
				return out, "ACL GETUSER " + dexValkeyArg(account), nil
			}
		}
		if err == nil {
			err = fmt.Errorf("there is no account %s", account)
		}
		return nil, "", err
	}
	return nil, "", fmt.Errorf("grants are not read on this kind of database")
}

func dexAccessOn(ctx context.Context, ad dexAdapter, engine string, ref dexObjectRef) (dexAccessMatrix, error) {
	switch engine {
	case dexMySQL:
		if ref.Database == "" {
			return dexAccessMatrix{}, fmt.Errorf("name a database")
		}
		my, err := dexMyAccessRead(ctx, ad)
		if err != nil {
			return dexAccessMatrix{}, err
		}
		return my.on(ref.Database, ref.Name), nil
	case dexPostgres:
		return dexPGAccessOn(ctx, ad, ref)
	case dexMongoDB:
		if ref.Database == "" {
			return dexAccessMatrix{}, fmt.Errorf("name a database")
		}
		return dexMGAccessOn(ctx, ad, ref)
	case dexValkey:
		return dexVKAccessOn(ctx, ad, ref)
	}
	return dexAccessMatrix{}, fmt.Errorf("privileges are not read on this kind of database")
}

// ---------------------------------------------------------------- MySQL

func dexMyAccount(user, host string) string {
	return dexQuoteLiteral(dexMySQL, user) + "@" + dexQuoteLiteral(dexMySQL, host)
}

var dexGrantSecret = regexp.MustCompile(`(?i)\s+IDENTIFIED\s+(BY|VIA|WITH)\s+.*?(\s+REQUIRE\b|\s+WITH\b|$)`)

// dexGrantText is a line of SHOW GRANTS without what MariaDB and old versions of MySQL put in it:
// IDENTIFIED BY PASSWORD '<hash>'.
func dexGrantText(s string) string { return dexGrantSecret.ReplaceAllString(s, "$2") }

type dexMyGrant struct {
	who    string // 'user'@'host' as the server writes it
	db     string // "" global; may be a pattern
	table  string // "" the whole database
	column string
	priv   string
}

type dexMyAccess struct {
	accounts []dexAccount
	grants   []dexMyGrant
	roles    map[string][]string        // account → the roles granted to it directly
	defaults map[string]map[string]bool // … and those active when it signs in
	all      bool                       // activate_all_roles_on_login
	revoked  map[string]map[string]bool // "who\x00db" → privileges taken back there (partial_revokes)
	literal  bool                       // partial_revokes: a database name is not a pattern
	stmts    []string
	note     string
}

func dexMyWho(user, host string) string { return "'" + user + "'@'" + host + "'" }

func dexMyAccessRead(ctx context.Context, ad dexAdapter) (*dexMyAccess, error) {
	s, err := dexCheckAsk(ctx, ad, dexMySQL)
	if err != nil {
		return nil, err
	}
	m := &dexMyAccess{roles: map[string][]string{}, defaults: map[string]map[string]bool{}, revoked: map[string]map[string]bool{}}
	read := func(sql string, limit int) (dexResultSet, error) {
		m.stmts = append(m.stmts, sql)
		return dexCheckQuery(ctx, ad, dexQueryRequest{SQL: sql, Limit: limit})
	}
	// The hash is compared with empty on the server; it is not selected.
	sql := `SELECT User, Host, plugin, IF(COALESCE(authentication_string, '') = '', 1, 0) AS no_password, account_locked, password_expired, password_lifetime, CAST(password_last_changed AS CHAR) AS changed, Super_priv, '' AS is_role FROM mysql.user ORDER BY User, Host`
	if s.Flavor == "mariadb" {
		sql = `SELECT u.User, u.Host, u.plugin, IF(COALESCE(u.authentication_string, '') = '', 1, 0) AS no_password, IF(COALESCE(JSON_VALUE(g.Priv, '$.account_locked'), 0) IN ('1', 'true'), 'Y', 'N') AS account_locked, u.password_expired, NULL AS password_lifetime, NULL AS changed, u.Super_priv, u.is_role FROM mysql.user u LEFT JOIN mysql.global_priv g ON g.User = u.User AND g.Host = u.Host ORDER BY u.User, u.Host`
	}
	users, err := read(sql, 2000)
	if err != nil && s.Flavor == "mariadb" { // before 10.4 there is no global_priv
		m.stmts = nil
		users, err = read(`SELECT User, Host, plugin, IF(COALESCE(authentication_string, '') = '' AND COALESCE(Password, '') = '', 1, 0) AS no_password, 'N' AS account_locked, password_expired, NULL AS password_lifetime, NULL AS changed, Super_priv, is_role FROM mysql.user ORDER BY User, Host`, 2000)
	}
	if err != nil {
		return nil, err
	}

	if s.Flavor == "mariadb" {
		if set, err := read(`SELECT Role, '' AS role_host, User, Host FROM mysql.roles_mapping`, 5000); err == nil {
			m.addRoles(set)
		}
		if set, err := read(`SELECT User, Host, default_role FROM mysql.user WHERE COALESCE(default_role, '') <> ''`, 5000); err == nil {
			for _, r := range set.Rows {
				m.setDefault(dexMyWho(dexStr(r[0]), dexStr(r[1])), dexMyWho(dexStr(r[2]), ""))
			}
		}
	} else if !dexVersionLess(s.Major, s.Minor, "8.0") {
		if set, err := read(`SELECT FROM_USER, FROM_HOST, TO_USER, TO_HOST FROM mysql.role_edges`, 5000); err == nil {
			m.addRoles(set)
		}
		if set, err := read(`SELECT USER, HOST, DEFAULT_ROLE_USER, DEFAULT_ROLE_HOST FROM mysql.default_roles`, 5000); err == nil {
			for _, r := range set.Rows {
				m.setDefault(dexMyWho(dexStr(r[0]), dexStr(r[1])), dexMyWho(dexStr(r[2]), dexStr(r[3])))
			}
		}
		if set, err := read(`SELECT @@GLOBAL.activate_all_roles_on_login, @@GLOBAL.mandatory_roles`, 1); err == nil && len(set.Rows) == 1 {
			m.all, _ = dexBool(dexStr(set.Rows[0][0]))
			if v := dexStr(set.Rows[0][1]); v != "" {
				m.note = "mandatory_roles gives every account " + v + ". Those roles are not counted here."
			}
		}
		// Only the restrictions: the same column holds the second password's hash.
		if set, err := read(`SELECT User, Host, CAST(JSON_EXTRACT(User_attributes, '$.Restrictions') AS CHAR) AS restrictions, @@GLOBAL.partial_revokes AS partial_revokes FROM mysql.user`, 2000); err == nil {
			for _, r := range set.Rows {
				m.literal, _ = dexBool(dexStr(r[3]))
				var list []struct {
					Database   string
					Privileges []string
				}
				if json.Unmarshal([]byte(dexStr(r[2])), &list) != nil {
					continue
				}
				for _, x := range list {
					set := map[string]bool{}
					for _, p := range x.Privileges {
						set[strings.ToUpper(p)] = true
					}
					m.revoked[dexMyWho(dexStr(r[0]), dexStr(r[1]))+"\x00"+x.Database] = set
				}
			}
		}
	}

	set, err := read(`SELECT GRANTEE, '' AS TABLE_SCHEMA, '' AS TABLE_NAME, '' AS COLUMN_NAME, PRIVILEGE_TYPE FROM information_schema.USER_PRIVILEGES
UNION ALL SELECT GRANTEE, TABLE_SCHEMA, '', '', PRIVILEGE_TYPE FROM information_schema.SCHEMA_PRIVILEGES
UNION ALL SELECT GRANTEE, TABLE_SCHEMA, TABLE_NAME, '', PRIVILEGE_TYPE FROM information_schema.TABLE_PRIVILEGES
UNION ALL SELECT GRANTEE, TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, PRIVILEGE_TYPE FROM information_schema.COLUMN_PRIVILEGES`, dexMaxLimit)
	if err != nil {
		return nil, err
	}
	if set.Truncated {
		m.note = "There are too many grants to read them all, so an answer of no may be wrong."
	}
	for _, r := range set.Rows {
		m.grants = append(m.grants, dexMyGrant{who: dexStr(r[0]), db: dexStr(r[1]), table: dexStr(r[2]), column: dexStr(r[3]), priv: strings.ToUpper(dexStr(r[4]))})
	}

	isRole := map[string]bool{}
	for _, rs := range m.roles {
		for _, r := range rs {
			isRole[r] = true
		}
	}
	for _, r := range users.Rows {
		c := func(i int) string { return dexStr(r[i]) }
		a := dexAccount{Name: c(0), Host: c(1), Auth: c(2), Locked: c(4) == "Y", Super: c(8) == "Y", Login: true, Roles: []string{}}
		who := dexMyWho(a.Name, a.Host)
		// A MySQL role is an account that cannot sign in: locked, and granted to someone or
		// without a password.
		if c(9) == "Y" || isRole[who] && a.Locked || a.Locked && c(3) == "1" && c(5) == "Y" {
			a.Login, a.Locked = false, false
		}
		a.NoPass = a.Login && c(3) == "1" && (a.Auth == "" || strings.Contains(a.Auth, "password"))
		if c(5) == "Y" && a.Login {
			a.Expiry = "expired"
		} else if n := c(6); n != "" && n != "0" {
			a.Expiry = n + " days after a change"
		}
		if ch := c(7); ch != "" {
			a.Facts = append(a.Facts, dexProp{"Password changed", ch})
		}
		for _, x := range m.roles[who] {
			label := x
			if !m.active(who, x) {
				label += " (not active on sign-in)"
			}
			a.Roles = append(a.Roles, label)
		}
		m.accounts = append(m.accounts, a)
	}
	return m, nil
}

func (m *dexMyAccess) addRoles(set dexResultSet) {
	for _, r := range set.Rows {
		to := dexMyWho(dexStr(r[2]), dexStr(r[3]))
		m.roles[to] = append(m.roles[to], dexMyWho(dexStr(r[0]), dexStr(r[1])))
	}
}

func (m *dexMyAccess) setDefault(who, role string) {
	if m.defaults[who] == nil {
		m.defaults[who] = map[string]bool{}
	}
	m.defaults[who][role] = true
}

func (m *dexMyAccess) active(who, role string) bool { return m.all || m.defaults[who][role] }

// dexMyLike matches a database name against the pattern a grant holds.
func dexMyLike(pattern, name string) bool {
	var re strings.Builder
	re.WriteString("(?s)^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case c == '\\' && i+1 < len(pattern):
			i++
			re.WriteString(regexp.QuoteMeta(string(pattern[i])))
		case c == '%':
			re.WriteString(".*")
		case c == '_':
			re.WriteString(".")
		default:
			re.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	ok, _ := regexp.MatchString(re.String()+"$", name)
	return ok
}

// dbGrant is the one database-level entry that counts for an account: the server uses the most
// specific that matches and does not add the others up.
func (m *dexMyAccess) dbGrant(who, db string) string {
	best, bestAt := "", -1
	for _, g := range m.grants {
		if g.who != who || g.db == "" || g.table != "" {
			continue
		}
		at := strings.IndexAny(strings.NewReplacer(`\_`, "xx", `\%`, "xx").Replace(g.db), "%_")
		switch {
		case at < 0 || m.literal:
			if strings.ReplaceAll(g.db, `\`, "") != db && g.db != db {
				continue
			}
			at = 1 << 20
		case !dexMyLike(g.db, db):
			continue
		}
		if at > bestAt {
			best, bestAt = g.db, at
		}
	}
	return best
}

// find is the grant that gives one account or role a privilege on an object, "" for none.
func (m *dexMyAccess) find(who, db, table, priv string) (from, columns string) {
	global, inDB, onTable := false, false, false
	var cols []string
	entry := m.dbGrant(who, db)
	for _, g := range m.grants {
		if g.who != who || g.priv != priv {
			continue
		}
		switch {
		case g.db == "":
			global = true
		case g.table == "":
			inDB = inDB || g.db == entry
		case g.db == db && g.table == table && table != "":
			if g.column == "" {
				onTable = true
			} else {
				cols = append(cols, g.column)
			}
		}
	}
	if global && m.revoked[who+"\x00"+db][priv] {
		global = false
	}
	switch {
	case global:
		return "granted on *.*", ""
	case inDB:
		return "granted on " + dexQuoteIdent(dexMySQL, entry) + ".*", ""
	case onTable:
		return "granted on the table", ""
	case len(cols) > 0:
		sort.Strings(cols)
		return "granted on columns", strings.Join(cols, ", ")
	}
	return "", ""
}

var dexMyActions = []dexAction{{"SELECT", "Read rows"}, {"INSERT", "Add rows"}, {"UPDATE", "Change rows"}, {"DELETE", "Delete rows"},
	{"CREATE", "Create it"}, {"ALTER", "Change its definition"}, {"INDEX", "Add and drop indexes"}, {"DROP", "Drop or empty it"}, {"TRIGGER", "Make triggers"}}

func (m *dexMyAccess) on(db, table string) dexAccessMatrix {
	mx := dexAccessMatrix{Actions: dexMyActions, Rows: []dexAccessRow{}, Note: m.note, Statements: m.stmts}
	for _, a := range m.accounts {
		who := dexMyWho(a.Name, a.Host)
		row := dexAccessRow{Account: a.id(), Login: a.Login, Can: map[string]dexCan{}}
		if a.Locked {
			row.Note = "The account is locked, so it cannot sign in."
		}
		for _, act := range dexMyActions {
			row.Can[act.ID] = m.can(who, db, table, act.ID)
		}
		mx.Rows = append(mx.Rows, row)
	}
	return mx
}

// can goes through the account and then its roles. A role that has to be switched on first is
// said, not counted.
func (m *dexMyAccess) can(who, db, table, priv string) dexCan {
	best := dexCan{Why: "No grant of " + priv + " covers it."}
	seen := map[string]bool{}
	type step struct {
		who, via string
		active   bool
	}
	queue := []step{{who, "", true}}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		if seen[s.who] {
			continue
		}
		seen[s.who] = true
		if from, cols := m.find(s.who, db, table, priv); from != "" {
			c := dexCan{Can: s.active, Part: cols, Why: priv + " is " + from + s.via + "."}
			if cols != "" {
				c.Why = priv + " is granted on these columns only" + s.via + ": " + cols + "."
			}
			if !s.active {
				c.Why = priv + " is " + from + s.via + ", but the role is not active on sign-in: SET ROLE first."
			}
			if c.Can && c.Part == "" {
				return c
			}
			if c.Can && !best.Can || !best.Can && best.Why[:3] == "No " {
				best = c
			}
		}
		for _, r := range m.roles[s.who] {
			// A role inside a role is active with it.
			queue = append(queue, step{r, " through the role " + r, s.active && (s.who != who || m.active(who, r))})
		}
	}
	return best
}

// ---------------------------------------------------------------- PostgreSQL

const dexPGAccountsSQL = `SELECT r.rolname, r.rolcanlogin, r.rolsuper, r.rolcreaterole, r.rolcreatedb, r.rolreplication, r.rolbypassrls, r.rolinherit, r.rolconnlimit, r.rolvaliduntil::text AS valid_until,
       (r.rolvaliduntil < now()) AS expired, coalesce((SELECT string_agg(g.rolname, ',' ORDER BY g.rolname) FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid WHERE m.member = r.oid), '') AS member_of
FROM pg_roles r WHERE r.rolname !~ '^pg_' ORDER BY r.rolname`

func dexPGAccounts(ctx context.Context, ad dexAdapter) ([]dexAccount, string, error) {
	set, err := dexCheckQuery(ctx, ad, dexQueryRequest{SQL: dexPGAccountsSQL, Limit: 2000})
	out := []dexAccount{}
	for i := range set.Rows {
		r := dexCheckRowOf(set, i)
		a := dexAccount{Name: r["rolname"], Login: r["rolcanlogin"] == "true", Super: r["rolsuper"] == "true", Roles: []string{}}
		if r["member_of"] != "" {
			a.Roles = strings.Split(r["member_of"], ",")
		}
		if v := r["valid_until"]; v != "" && v != "infinity" {
			a.Expiry = v
			if r["expired"] == "true" {
				a.Expiry = "expired " + v
			}
		}
		for _, f := range [][2]string{{"rolcreaterole", "Creates roles"}, {"rolcreatedb", "Creates databases"}, {"rolreplication", "Replication"}, {"rolbypassrls", "Skips row security"}} {
			if r[f[0]] == "true" {
				a.Facts = append(a.Facts, dexProp{f[1], "yes"})
			}
		}
		if r["rolinherit"] == "false" {
			a.Facts = append(a.Facts, dexProp{"Uses its roles' privileges", "only after SET ROLE"})
		}
		if n := r["rolconnlimit"]; n != "-1" {
			a.Facts = append(a.Facts, dexProp{"Most connections", n})
		}
		out = append(out, a)
	}
	return out, dexPGAccountsSQL, err
}

// dexPGGrantsSQL lists what was granted to a role in this database, and what it owns.
const dexPGGrantsSQL = `WITH r AS (SELECT oid, rolname FROM pg_roles WHERE rolname = {role})
SELECT line FROM (
  SELECT 1 AS n, 'Member of ' || quote_ident(g.rolname) AS line FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid JOIN r ON r.oid = m.member
  UNION ALL SELECT 2, 'GRANT ' || string_agg(x.privilege_type, ', ' ORDER BY x.privilege_type) || ' ON DATABASE ' || quote_ident(d.datname) FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) x JOIN r ON r.oid = x.grantee GROUP BY d.datname
  UNION ALL SELECT 3, 'GRANT ' || string_agg(x.privilege_type, ', ' ORDER BY x.privilege_type) || ' ON SCHEMA ' || quote_ident(n.nspname) FROM pg_namespace n CROSS JOIN LATERAL aclexplode(n.nspacl) x JOIN r ON r.oid = x.grantee GROUP BY n.nspname
  UNION ALL SELECT 4, 'GRANT ' || string_agg(x.privilege_type, ', ' ORDER BY x.privilege_type) || ' ON ' || c.oid::regclass::text FROM pg_class c CROSS JOIN LATERAL aclexplode(c.relacl) x JOIN r ON r.oid = x.grantee WHERE c.relowner <> r.oid GROUP BY c.oid
  UNION ALL SELECT 5, 'GRANT ' || x.privilege_type || ' (' || string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum) || ') ON ' || a.attrelid::regclass::text FROM pg_attribute a CROSS JOIN LATERAL aclexplode(a.attacl) x JOIN r ON r.oid = x.grantee GROUP BY a.attrelid, x.privilege_type
  UNION ALL SELECT 6, 'Owns ' || c.oid::regclass::text FROM pg_class c JOIN r ON r.oid = c.relowner JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f') AND n.nspname !~ '^(pg_|information_schema$)'
) x ORDER BY n, line`

var dexPGActions = []dexAction{{"SELECT", "Read rows"}, {"INSERT", "Add rows"}, {"UPDATE", "Change rows"}, {"DELETE", "Delete rows"},
	{"TRUNCATE", "Empty it"}, {"REFERENCES", "Refer to it by a foreign key"}, {"TRIGGER", "Make triggers"}, {"OWNER", "Change, index or drop it"}}

var dexPGSchemaActions = []dexAction{{"USAGE", "Use what is in it"}, {"CREATE", "Create objects in it"}, {"OWNER", "Change or drop it"}}

func dexPGAccessOn(ctx context.Context, ad dexAdapter, ref dexObjectRef) (dexAccessMatrix, error) {
	mx := dexAccessMatrix{Rows: []dexAccessRow{}}
	schema := ref.Schema
	if schema == "" {
		schema = "public"
	}
	lit := func(s string) string { return dexQuoteLiteral(dexPostgres, s) }
	if ref.Name == "" {
		mx.Actions = dexPGSchemaActions
	} else {
		mx.Actions = dexPGActions
	}
	// A grant reaches a role from itself, from PUBLIC (0), or from a role whose privileges it has.
	from := `(SELECT string_agg(DISTINCT CASE WHEN x.grantee = 0 THEN 'everyone (PUBLIC)' WHEN x.grantee = r.oid THEN 'the role itself' ELSE 'the role ' || pg_get_userbyid(x.grantee) END, ', ')
        FROM aclexplode(%s) x WHERE x.privilege_type = '%s' AND (x.grantee = 0 OR pg_has_role(r.oid, x.grantee, 'USAGE')))`
	cols := []string{"r.rolname", "r.rolcanlogin", "r.rolsuper", "has_database_privilege(r.oid, current_database(), 'CONNECT') AS connects", "has_schema_privilege(r.oid, n.oid, 'USAGE') AS uses_schema"}
	var sql string
	if ref.Name == "" {
		cols = append(cols, "pg_has_role(r.oid, n.nspowner, 'USAGE') AS owns", "false AS rls", "pg_get_userbyid(n.nspowner) AS owner")
		for _, p := range []string{"USAGE", "CREATE"} {
			cols = append(cols, fmt.Sprintf("has_schema_privilege(r.oid, n.oid, '%s') AS can_%s", p, strings.ToLower(p)), fmt.Sprintf(from, "coalesce(n.nspacl, acldefault('n', n.nspowner))", p)+" AS from_"+strings.ToLower(p))
		}
		sql = "SELECT " + strings.Join(cols, ",\n       ") + "\nFROM pg_roles r CROSS JOIN pg_namespace n WHERE n.nspname = " + lit(schema)
	} else {
		cols = append(cols, "pg_has_role(r.oid, c.relowner, 'USAGE') AS owns", "(c.relrowsecurity AND NOT r.rolbypassrls AND (c.relforcerowsecurity OR NOT pg_has_role(r.oid, c.relowner, 'USAGE'))) AS rls", "pg_get_userbyid(c.relowner) AS owner")
		for _, act := range dexPGActions[:7] {
			p, lp := act.ID, strings.ToLower(act.ID)
			cols = append(cols, fmt.Sprintf("has_table_privilege(r.oid, c.oid, '%s') AS can_%s", p, lp), fmt.Sprintf(from, "coalesce(c.relacl, acldefault('r', c.relowner))", p)+" AS from_"+lp)
			if p == "SELECT" || p == "INSERT" || p == "UPDATE" || p == "REFERENCES" {
				cols = append(cols, fmt.Sprintf("(SELECT string_agg(a.attname, ', ' ORDER BY a.attnum) FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attacl IS NOT NULL AND has_column_privilege(r.oid, c.oid, a.attnum, '%s')) AS part_%s", p, lp))
			}
		}
		sql = "SELECT " + strings.Join(cols, ",\n       ") + "\nFROM pg_roles r CROSS JOIN pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = " + lit(schema) + " AND c.relname = " + lit(ref.Name) + " AND c.relkind IN ('r', 'p', 'v', 'm', 'f')"
	}
	sql += " AND r.rolname !~ '^pg_' ORDER BY r.rolname"
	mx.Statements = []string{sql}
	set, err := dexCheckQuery(ctx, ad, dexQueryRequest{SQL: sql, Database: ref.Database, Limit: 2000})
	if err != nil {
		return mx, err
	}
	if len(set.Rows) == 0 {
		if ref.Name == "" {
			return mx, fmt.Errorf("there is no schema %s in this database", schema)
		}
		return mx, fmt.Errorf("there is no table or view %s.%s in this database", schema, ref.Name)
	}
	for i := range set.Rows {
		r := dexCheckRowOf(set, i)
		super := r["rolsuper"] == "true"
		row := dexAccessRow{Account: r["rolname"], Login: r["rolcanlogin"] == "true", Can: map[string]dexCan{}}
		var notes []string
		if r["connects"] != "true" {
			notes = append(notes, "It may not connect to this database.")
		}
		if ref.Name != "" && r["uses_schema"] != "true" {
			notes = append(notes, "It has no USAGE on the schema "+schema+", so it cannot reach the table by name.")
		}
		if r["rls"] == "true" && !super {
			notes = append(notes, "Row security is on: a policy decides which rows it sees.")
		}
		row.Note = strings.Join(notes, " ")
		reach := super || r["connects"] == "true" && (ref.Name == "" || r["uses_schema"] == "true")
		for _, act := range mx.Actions {
			lp := strings.ToLower(act.ID)
			c := dexCan{Why: "No grant of " + act.ID + " reaches it."}
			switch {
			case super:
				c = dexCan{Can: true, Why: "It is a superuser: privileges are not checked."}
			case act.ID == "OWNER":
				c = dexCan{Can: r["owns"] == "true", Why: "Only the owner, " + r["owner"] + ", may."}
				if c.Can {
					c.Why = "It owns this, or has the owner's role (" + r["owner"] + ")."
				}
			case r["can_"+lp] == "true":
				c = dexCan{Can: true, Why: act.ID + " is granted to " + r["from_"+lp] + "."}
				if r["from_"+lp] == "" { // pg_read_all_data and the like grant without an entry
					c.Why = "One of the server's own roles gives it, such as pg_read_all_data."
				}
			case r["part_"+lp] != "":
				c = dexCan{Can: true, Part: r["part_"+lp], Why: act.ID + " is granted on these columns only: " + r["part_"+lp] + "."}
			}
			if c.Can && !reach {
				c.Can, c.Part, c.Why = false, "", c.Why+" "+strings.Join(notes, " ")
			}
			row.Can[act.ID] = c
		}
		mx.Rows = append(mx.Rows, row)
	}
	return mx, nil
}

// ---------------------------------------------------------------- MongoDB

type dexMGUser struct {
	User  string `bson:"user"`
	DB    string `bson:"db"`
	Roles []struct {
		Role string `bson:"role"`
		DB   string `bson:"db"`
	} `bson:"roles"`
	Mechanisms []string `bson:"mechanisms"`
	Privileges []struct {
		Resource struct {
			DB          *string `bson:"db"`
			Collection  *string `bson:"collection"`
			Cluster     bool    `bson:"cluster"`
			AnyResource bool    `bson:"anyResource"`
		} `bson:"resource"`
		Actions []string `bson:"actions"`
	} `bson:"inheritedPrivileges"`
}

// dexMGUsers never asks for showCredentials.
func dexMGUsers(ctx context.Context, ad dexAdapter, who any, privileges bool) ([]dexMGUser, error) {
	cmd := bson.D{{Key: "usersInfo", Value: who}}
	if privileges {
		cmd = append(cmd, bson.E{Key: "showPrivileges", Value: true})
	}
	js, err := bson.MarshalExtJSON(cmd, false, false)
	if err != nil {
		return nil, err
	}
	req := dexQueryRequest{Database: "admin"}
	req.Mongo.Operation, req.Mongo.Filter = "command", json.RawMessage(js)
	set, err := dexCheckQuery(ctx, ad, req)
	if err != nil || len(set.Documents) == 0 {
		return nil, err
	}
	return dexMGParseUsers(set.Documents[0])
}

func dexMGParseUsers(raw json.RawMessage) ([]dexMGUser, error) {
	var out struct {
		Users []dexMGUser `bson:"users"`
	}
	err := bson.UnmarshalExtJSON(raw, false, &out)
	return out.Users, err
}

func dexMGAccounts(ctx context.Context, ad dexAdapter) ([]dexAccount, error) {
	users, err := dexMGUsers(ctx, ad, bson.D{{Key: "forAllDBs", Value: true}}, false)
	out := []dexAccount{}
	for _, u := range users {
		a := dexAccount{Name: u.User, Host: u.DB, Login: true, Auth: strings.Join(u.Mechanisms, ", "), Roles: []string{}}
		for _, r := range u.Roles {
			a.Roles = append(a.Roles, r.Role+"@"+r.DB)
			a.Super = a.Super || r.Role == "root" || r.Role == "__system"
		}
		out = append(out, a)
	}
	return out, err
}

func dexMGGrants(ctx context.Context, ad dexAdapter, account, db string) ([]string, string, error) {
	users, err := dexMGUsers(ctx, ad, bson.D{{Key: "user", Value: account}, {Key: "db", Value: db}}, true)
	stmt := fmt.Sprintf(`db.getSiblingDB("admin").runCommand({ usersInfo: { user: %q, db: %q }, showPrivileges: true })`, account, db)
	out := []string{}
	for _, u := range users {
		for _, p := range u.Privileges {
			on := "the cluster"
			switch r := p.Resource; {
			case r.AnyResource:
				on = "everything"
			case r.DB != nil:
				d, c := *r.DB, ""
				if r.Collection != nil {
					c = *r.Collection
				}
				if d == "" {
					d = "any database"
				}
				if c == "" {
					c = "any collection"
				}
				on = d + ", " + c
			}
			out = append(out, on+": "+strings.Join(p.Actions, ", "))
		}
	}
	return out, stmt, err
}

var dexMGActions = []dexAction{{"find", "Read documents"}, {"insert", "Add documents"}, {"update", "Change documents"}, {"remove", "Delete documents"},
	{"createIndex", "Add indexes"}, {"dropIndex", "Drop indexes"}, {"createCollection", "Create it"}, {"dropCollection", "Drop it"}}

func dexMGAccessOn(ctx context.Context, ad dexAdapter, ref dexObjectRef) (dexAccessMatrix, error) {
	mx := dexAccessMatrix{Actions: dexMGActions, Rows: []dexAccessRow{}, Statements: []string{`db.getSiblingDB("admin").runCommand({ usersInfo: { user: "<account>", db: "<its database>" }, showPrivileges: true })`}}
	list, err := dexMGUsers(ctx, ad, bson.D{{Key: "forAllDBs", Value: true}}, false)
	if err != nil {
		return mx, err
	}
	for i, u := range list {
		if i >= 100 {
			mx.Note = "Only the first 100 accounts are shown."
			break
		}
		full, err := dexMGUsers(ctx, ad, bson.D{{Key: "user", Value: u.User}, {Key: "db", Value: u.DB}}, true)
		if err != nil {
			return mx, err
		}
		for _, f := range full {
			mx.Rows = append(mx.Rows, dexMGCan(f, ref))
		}
	}
	return mx, nil
}

func dexMGCan(u dexMGUser, ref dexObjectRef) dexAccessRow {
	row := dexAccessRow{Account: u.User + "@" + u.DB, Login: true, Can: map[string]dexCan{}}
	var roles []string
	for _, r := range u.Roles {
		roles = append(roles, r.Role+"@"+r.DB)
	}
	for _, act := range dexMGActions {
		c := dexCan{Why: "None of its roles allows " + act.ID + " here."}
		for _, p := range u.Privileges {
			r := p.Resource
			hit := r.AnyResource
			where := "everything"
			if r.DB != nil && r.Collection != nil {
				// "" is any, but never a system collection: those have to be named.
				hit = (*r.DB == "" || *r.DB == ref.Database) && (*r.Collection == ref.Name || *r.Collection == "" && !strings.HasPrefix(ref.Name, "system."))
				where = "this collection"
				if *r.Collection == "" {
					where = "the whole database"
				}
				if *r.DB == "" {
					where = "any database"
				}
			}
			if !hit {
				continue
			}
			for _, x := range p.Actions {
				if x == act.ID || x == "anyAction" {
					c = dexCan{Can: true, Why: act.ID + " is allowed on " + where + ", from its roles: " + strings.Join(roles, ", ") + "."}
				}
			}
		}
		row.Can[act.ID] = c
	}
	return row
}

// ---------------------------------------------------------------- Valkey

func dexVKDo(ctx context.Context, ad dexAdapter, args ...string) (dexRESPValue, error) {
	var q []string
	for _, a := range args {
		q = append(q, dexValkeyArg(a))
	}
	set, err := dexCheckQuery(ctx, ad, dexQueryRequest{Command: strings.Join(q, " "), Limit: dexMaxLimit})
	var v dexRESPValue
	if err == nil {
		err = json.Unmarshal(set.Payload, &v)
	}
	return v, err
}

// dexVKAccounts reads ACL GETUSER, whose reply holds the password hashes: only how many there are
// is kept.
func dexVKAccounts(ctx context.Context, ad dexAdapter) ([]dexAccount, error) {
	users, err := dexVKDo(ctx, ad, "ACL", "USERS")
	if err != nil {
		return nil, err
	}
	out := []dexAccount{}
	for _, name := range users.strs() {
		v, err := dexVKDo(ctx, ad, "ACL", "GETUSER", name)
		if err != nil {
			return nil, err
		}
		a := dexAccount{Name: name, Login: true, Roles: []string{}}
		kv := map[string]dexRESPValue{}
		for i := 0; i+1 < len(v.Items); i += 2 {
			kv[v.Items[i].text()] = v.Items[i+1]
		}
		for _, p := range v.Pairs {
			kv[p.Key.text()] = p.Value
		}
		a.Locked = true
		for _, f := range append(kv["flags"].strs(), "") {
			a.Locked = a.Locked && f != "on"
			a.NoPass = a.NoPass || f == "nopass"
		}
		a.Auth = fmt.Sprintf("%d passwords", len(kv["passwords"].Items))
		if len(kv["passwords"].Items) == 1 {
			a.Auth = "a password"
		}
		if a.NoPass {
			a.Auth = "no password needed"
		}
		for _, k := range []string{"commands", "keys", "channels"} {
			t := kv[k].text()
			if kv[k].Kind == dexRESPArray || kv[k].Kind == dexRESPSet {
				t = strings.Join(kv[k].strs(), " ")
			}
			if t == "" {
				t = "none"
			}
			a.Facts = append(a.Facts, dexProp{strings.ToUpper(k[:1]) + k[1:], t})
		}
		a.Super = strings.HasPrefix(kv["commands"].text(), "+@all") && strings.Contains(a.Facts[1].Value, "~*")
		out = append(out, a)
	}
	return out, nil
}

var dexVKActions = []dexAction{{"GET", "Read a string"}, {"HGETALL", "Read a hash"}, {"SET", "Write a string"}, {"DEL", "Delete it"}, {"EXPIRE", "Set its expiry"}}

func dexVKAccessOn(ctx context.Context, ad dexAdapter, ref dexObjectRef) (dexAccessMatrix, error) {
	mx := dexAccessMatrix{Actions: dexVKActions, Rows: []dexAccessRow{}, Statements: []string{"ACL DRYRUN <account> GET " + dexValkeyArg(ref.Name)}}
	if ref.Name == "" {
		return mx, fmt.Errorf("name a key")
	}
	users, err := dexVKDo(ctx, ad, "ACL", "USERS")
	if err != nil {
		return mx, err
	}
	for _, name := range users.strs() {
		row := dexAccessRow{Account: name, Login: true, Can: map[string]dexCan{}}
		for _, act := range dexVKActions {
			args := []string{"ACL", "DRYRUN", name, act.ID, ref.Name}
			switch act.ID {
			case "SET":
				args = append(args, "x")
			case "EXPIRE":
				args = append(args, "1")
			}
			v, err := dexVKDo(ctx, ad, args...)
			if err != nil {
				return mx, err
			}
			c := dexCan{Can: v.text() == "OK", Why: v.text()}
			if c.Can {
				c.Why = "Its rules allow " + act.ID + " on this key."
			}
			row.Can[act.ID] = c
		}
		mx.Rows = append(mx.Rows, row)
	}
	return mx, nil
}

// ---------------------------------------------------------------- run as

// dexHeldAccount is an account DBCanvas made on a node and knows the password of.
type dexHeldAccount struct {
	Name    string `json:"name"`
	What    string `json:"what"`
	Current bool   `json:"current,omitempty"` // the one the Explorer connects as
	pass    string
}

func dexHeldFrom(engine string, secrets json.RawMessage) []dexHeldAccount {
	var out []dexHeldAccount
	add := func(name, pass, what string) {
		for _, h := range out {
			if h.Name == name {
				return
			}
		}
		if name != "" && pass != "" {
			out = append(out, dexHeldAccount{Name: name, What: what, pass: pass})
		}
	}
	switch engine {
	case dexMySQL:
		var s pxcSecrets
		_ = json.Unmarshal(secrets, &s)
		admin := s.AdminUser
		if admin == "" {
			admin = "admin"
		}
		add(admin, s.AdminPassword, "administration")
		add(s.AppUser, s.AppPassword, "the application")
		add(s.MonitorUser, s.MonitorPassword, "monitoring, by ProxySQL")
		add(s.ReplUser, s.ReplPassword, "replication")
		add(s.ClusterUser, s.ClusterPassword, "cluster administration")
	case dexPostgres:
		var s pgSecrets
		_ = json.Unmarshal(secrets, &s)
		if s.SuperPassword == "" {
			s = pgFamilySecrets()
		}
		add(s.Super(), s.SuperPassword, "administration")
		add(s.ReplUser, s.ReplPassword, "replication")
	case dexMongoDB:
		var s mongoSecrets
		_ = json.Unmarshal(secrets, &s)
		if s.AdminUser == "" {
			s.AdminUser = "admin"
		}
		add(s.AdminUser, s.AdminPassword, "administration")
		add(s.PMMUser, s.PMMPassword, "monitoring, by PMM")
		add(s.PBMUser, s.PBMPassword, "backups, by PBM")
		add(s.MCAUser, s.MCAPassword, "cluster administration")
		add(s.MCAReadOnlyUser, s.MCAReadOnlyPassword, "cluster administration, reading only")
	}
	return out
}

// dexHeldAccounts are the accounts DBCanvas holds for the server behind a connection. An endpoint in
// front of others (HAProxy, a router) signs in with a member's account, so the deployment is the one
// whose own account this connection uses. Valkey has one account, and an operator's or PMM's
// database keeps its accounts elsewhere: none of those has a choice to offer.
func (a *App) dexHeldAccounts(t dexTarget) []dexHeldAccount {
	out := []dexHeldAccount{}
	if t.K8s != nil || t.Conn.Transport != "network" || t.Stack.ID == 0 {
		return out
	}
	deps, err := a.store.ListDeployments(t.Stack.ID)
	if err != nil {
		return out
	}
	sort.SliceStable(deps, func(i, j int) bool { return deps[i].NodeID == t.DialNodeID && deps[j].NodeID != t.DialNodeID })
	for _, d := range deps {
		u, p, ok := a.dexCredentials(t.Conn.Engine, d)
		if d.State != DeployRunning || len(d.Secrets) == 0 || !ok || u != t.User || p != t.Pass {
			continue
		}
		if engine := dexSecretsEngine(d.Secrets); engine != t.Conn.Engine {
			continue // another engine's node, whose lab passwords are the same
		}
		for _, h := range dexHeldFrom(t.Conn.Engine, d.Secrets) {
			h.Current = h.Name == t.User
			out = append(out, h)
		}
		if len(out) < 2 {
			return []dexHeldAccount{}
		}
		return out
	}
	return out
}

// dexSecretsEngine tells whose secrets a deployment holds, by the names only that engine has.
func dexSecretsEngine(raw json.RawMessage) string {
	var k map[string]any
	_ = json.Unmarshal(raw, &k)
	switch {
	case k["superPassword"] != nil:
		return dexPostgres
	case k["keyFile"] != nil:
		return dexMongoDB
	case k["rootPassword"] != nil:
		return dexMySQL
	}
	return ""
}

// dexRunAs is the target with another of its accounts. "" keeps the one it has.
func (a *App) dexRunAs(t dexTarget, user string) (dexTarget, error) {
	if user == "" || user == t.User {
		return t, nil
	}
	for _, h := range a.dexHeldAccounts(t) {
		if h.Name == user {
			t.User, t.Pass, t.Conn.User = h.Name, h.pass, h.Name
			return t, nil
		}
	}
	return t, fmt.Errorf("DBCanvas holds no password for an account %s on this connection", user)
}
