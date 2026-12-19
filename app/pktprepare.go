package main

// pktprepare.go — make a directory or Kerberos recipe runnable on a fresh stack.
//
// A recipe whose action logs in through a directory (directory-login, slow-dependency) or
// with a Kerberos ticket (kerberos-login) needs three things a freshly deployed stack does
// not have: a user in the directory the server asks (the Intranet's OpenLDAP or the Samba
// AD DC), the database account mapped to it, and, for Kerberos, the server's service
// principal and keytab and a client that can kinit. POST /api/pktinspect/prepare says which
// are there and, with create, makes the missing user and account:
//
//   - the directory user: an inetOrgPerson under ou=People on the Intranet, or a Samba AD
//     user (which is also its Kerberos principal), with a generated password;
//   - Percona Server: CREATE USER 'u'@'%' IDENTIFIED WITH authentication_ldap_simple (or
//     _sasl, whichever plugin is active);
//   - PostgreSQL: CREATE ROLE "u" LOGIN (the pg_hba ldap or gss line was written at deploy);
//   - MongoDB: a $external user, "u" for LDAP (PLAIN) or "u@REALM" for GSSAPI, with read
//     on admin.
//
// What it creates carries a label ("created by DBCanvas Packets": the LDAP and AD
// description, the MySQL account's COMMENT, the PostgreSQL role's COMMENT, the MongoDB
// user's customData.createdBy), and POST /api/pktinspect/prepare/cleanup removes only
// what carries it: a user someone made by hand is never deleted, nor its password reset.
//
// The server configuration (the LDAP plugin, the pg_hba line, the mechanism, the keytab,
// the service principal) and the client's Kerberos tools are only checked: they are the
// deployment's, and the answer says what to change.
//
// Only the nodes of the recipe's path on the stack in the request are touched. Secrets
// reach a node on standard input, never in its argv or environment (a VM node's exec is
// an ssh command line). The generated password is in the answer to the call that set it,
// and nowhere else: not in a log, not on the capture, not in a later answer.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// pktPrepLabel marks what Packets created, so cleanup removes that and nothing else.
const pktPrepLabel = "created by DBCanvas Packets"

// pktPrepDefaultUser is the user prepared when the request names none.
const pktPrepDefaultUser = "pkt-user01"

// pktPrepUserRe is a user name a directory, MySQL (32), PostgreSQL and MongoDB all take,
// and that can be written inside quotes in SQL and a filter without escaping.
var pktPrepUserRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9._-]{0,31}$`)

// pktPrepReserved are accounts prepare never creates, resets or removes.
var pktPrepReserved = map[string]bool{
	"root": true, "admin": true, "administrator": true, "postgres": true, "mongod": true, "mongodb": true,
	"guest": true, "krbtgt": true, "mysql.sys": true, "mysql.session": true, "mysql.infoschema": true,
	"replication": true, "repl": true, "pmm": true, "monitor": true, "proxysql": true, "clustercheck": true,
}

// pktPrepBody is the request of both endpoints.
type pktPrepBody struct {
	Recipe  string   `json:"recipe"`
	StackID int64    `json:"stackId"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	User    string   `json:"user"`
	Create  bool     `json:"create"`
	Include []string `json:"include,omitempty"`
}

// pktPrepItem is one thing the login needs.
type pktPrepItem struct {
	// ID: directory-user, db-account, server-config, keytab, service-principal, client-kerberos.
	ID     string `json:"id"`
	What   string `json:"what"`
	Node   string `json:"node,omitempty"`
	NodeID string `json:"nodeId,omitempty"`
	// State: ok | missing | created | reset | removed | kept | cannot | error.
	State string `json:"state"`
	// ByPackets says the item carries the Packets label: cleanup removes it.
	ByPackets bool `json:"byPackets,omitempty"`
	// Creatable says create would make it (a missing user or account).
	Creatable bool   `json:"creatable,omitempty"`
	Note      string `json:"note,omitempty"`
}

// pktPrepResult is the answer of both endpoints.
type pktPrepResult struct {
	Recipe  string `json:"recipe"`
	StackID int64  `json:"stackId"`
	Engine  string `json:"engine"`
	Auth    string `json:"auth"`
	User    string `json:"user"`
	// LoginUser is what the action logs in as: the user, or user@REALM for MongoDB's
	// GSSAPI, whose $external user is named after the principal.
	LoginUser string        `json:"loginUser"`
	Directory string        `json:"directory,omitempty"`
	Server    string        `json:"server,omitempty"`
	Items     []pktPrepItem `json:"items"`
	// Ready: nothing is missing or broken. Missing counts the items create would make.
	Ready   bool `json:"ready"`
	Missing int  `json:"missing"`
	// Removable lists what cleanup would remove (the items with the Packets label).
	Removable []string `json:"removable,omitempty"`
	// Password is the directory user's new password, in the answer to the call that set it
	// and in no other: it is not logged, stored or put on a capture.
	Password string   `json:"password,omitempty"`
	Notes    []string `json:"notes,omitempty"`
}

// pktPrepNode is a node prepare runs a script on.
type pktPrepNode struct {
	StackID int64
	ID      string
	Label   string
	Type    string
}

// pktPrepEnv is everything prepare needs, resolved from the stack. The pure part
// (pktPrepare) works on this and an exec, so the tests need no node.
type pktPrepEnv struct {
	Recipe, Auth, Engine, User string
	StackID                    int64
	Client, Server, Dir        *pktPrepNode
	// DirType: intranet | sambaad. For Kerberos, Dir is the Samba AD DC (the KDC).
	DirType                         string
	DirAdminDN, DirAdminPW, DirBase string // the Intranet's
	Realm                           string // the Samba DC's
	DBAdminUser, DBAdminPW          string
	DBPort                          int
	ServerFQDN, Scope, PrimaryFQDN  string
	KeytabPath, Service             string
	// Problems are what makes the recipe impossible on this path whatever is created.
	Problems []string
	Notes    []string
}

// pktPrepExec runs a script on a node with an environment and a standard input, and
// returns its standard output; a non-zero exit is an error carrying its output.
type pktPrepExec func(ctx context.Context, n *pktPrepNode, script string, env []string, stdin []byte) (string, error)

// ---------------------------------------------------------------- scripts

// The directory user on the Intranet: the LDAP admin's password is the first line of
// standard input and the new user's the second; both go to files of this user only
// (ldapadd -y, ldappasswd -T), never to argv.
const pktPrepLDAPScript = `IFS= read -r ADMIN_PW || true
IFS= read -r NEWPW || true
umask 077
AF=$(mktemp) && NF=$(mktemp) || exit 1
trap 'rm -f "$AF" "$NF"' EXIT
printf '%s' "$ADMIN_PW" > "$AF"; unset ADMIN_PW
printf '%s' "$NEWPW" > "$NF"
DN="uid=$U,ou=People,$BASE"
OUT=$(ldapsearch -x -LLL -o ldif-wrap=no -H ldap://localhost -D "$ADMIN_DN" -y "$AF" -b "$DN" -s base "(objectClass=*)" uid description 2>/dev/null)
if [ -n "$OUT" ]; then
  echo exists=1
  printf '%s\n' "$OUT" | grep -qxF "description: $LABEL" && echo label=1
else
  echo exists=0
fi
case "$DO" in
create)
  if [ -z "$OUT" ]; then
    printf 'dn: %s\nobjectClass: inetOrgPerson\nuid: %s\ncn: %s\nsn: %s\ndescription: %s\n' "$DN" "$U" "$U" "$U" "$LABEL" |
      ldapadd -x -H ldap://localhost -D "$ADMIN_DN" -y "$AF" >/dev/null || exit 1
    echo created=1
  fi
  if [ -n "$NEWPW" ]; then
    ldappasswd -x -H ldap://localhost -D "$ADMIN_DN" -y "$AF" -T "$NF" "$DN" >/dev/null || exit 1
    echo password=1
  fi ;;
drop)
  if [ -n "$OUT" ] && printf '%s\n' "$OUT" | grep -qxF "description: $LABEL"; then
    ldapdelete -x -H ldap://localhost -D "$ADMIN_DN" -y "$AF" "$DN" >/dev/null || exit 1
    echo dropped=1
  fi ;;
esac
unset NEWPW
`

// The directory user on the Samba AD DC, which is also its Kerberos principal: through
// Samba's own Python bindings on the local sam.ldb (as samba-tool works), so the password
// is read from standard input by Python itself, never an argument or a variable. SPN, when set, is the
// server's service principal, checked; REALM is printed for MongoDB's user@REALM.
const pktPrepSambaScript = `exec python3 -c '
import os, sys
try:
    import ldb
    from samba.samdb import SamDB
    from samba.auth import system_session
    from samba.param import LoadParm
except Exception as e:
    print("no samba python bindings on this node: %s" % e, file=sys.stderr); sys.exit(1)
pw = sys.stdin.readline().rstrip("\n")
u, label, do, spn = os.environ["U"], os.environ["LABEL"], os.environ.get("DO", "check"), os.environ.get("SPN", "")
lp = LoadParm(); lp.load_default()
s = SamDB(url="/var/lib/samba/private/sam.ldb", session_info=system_session(), lp=lp)
print("realm=" + (lp.get("realm") or "").upper())
f = "(sAMAccountName=%s)" % ldb.binary_encode(u)
r = s.search(base=s.domain_dn(), scope=ldb.SCOPE_SUBTREE, expression=f, attrs=["description"])
mine = False
if len(r):
    print("exists=1")
    mine = label in [str(v) for v in r[0].get("description", [])]
    if mine: print("label=1")
else:
    print("exists=0")
if spn:
    q = s.search(base=s.domain_dn(), scope=ldb.SCOPE_SUBTREE, expression="(servicePrincipalName=%s)" % ldb.binary_encode(spn), attrs=["dn"])
    print("spn=%d" % (1 if len(q) else 0))
if do == "create":
    if not len(r):
        s.newuser(u, pw, description=label)
        print("created=1")
    elif mine and pw:
        s.setpassword(f, pw)
        print("password=1")
    if pw:
        s.setexpiry(f, 0, no_expiry_req=True)
elif do == "drop" and len(r) and mine:
    s.delete(str(r[0].dn))
    print("dropped=1")
'
`

// The database account, run on the server node as its administrator. The admin password
// is the first line of standard input. Q is the SQL (or, for MongoDB, the script reads
// what to do from DO).
const pktPrepMySQLScript = `IFS= read -r PW || true
C=$(command -v mysql || command -v mariadb) || { echo "no mysql client on this node"; exit 127; }
umask 077
CNF=$(mktemp) || exit 1
trap 'rm -f "$CNF"' EXIT
E=${PW//\\/\\\\}; E=${E//\"/\\\"}
printf '[client]\npassword="%s"\n' "$E" > "$CNF"
unset PW E
"$C" --defaults-file="$CNF" -h 127.0.0.1 -P "$P" -u "$AU" --connect-timeout=10 -N -B -e "$Q"
`

const pktPrepPostgresScript = `IFS= read -r PW || true
C=$(command -v psql || ls /usr/pgsql-*/bin/psql /usr/lib/postgresql/*/bin/psql 2>/dev/null | tail -1)
[ -n "$C" ] || { echo "no psql on this node"; exit 127; }
cd /tmp || exit 1
if [ "$(id -u)" = 0 ] && id postgres >/dev/null 2>&1 && command -v runuser >/dev/null 2>&1 &&
   runuser -u postgres -- "$C" -X -A -t -q -d postgres -c "SELECT 1" >/dev/null 2>&1; then
  unset PW
  exec runuser -u postgres -- "$C" -X -A -t -q -v ON_ERROR_STOP=1 -d postgres -c "$Q"
fi
export PGPASSWORD="$PW" PGHOST=127.0.0.1 PGPORT="$P" PGUSER="$AU" PGDATABASE=postgres PGCONNECT_TIMEOUT=10; unset PW
exec "$C" -X -A -t -q -v ON_ERROR_STOP=1 -c "$Q"
`

const pktPrepMongoJS = `const e = process.env;
const adm = db.getSiblingDB('admin');
if (e.AU) adm.auth(e.AU, e.DBCANVAS_PW);
const h = db.hello();
print('primary=' + ((h.isWritablePrimary || h.msg === 'isdbgrid') ? 1 : 0));
const mp = adm.runCommand({ getParameter: 1, authenticationMechanisms: 1 });
print('mechs=' + ((mp && mp.authenticationMechanisms) || []).join(','));
const ext = db.getSiblingDB('$external');
const u = ext.getUser(e.NAME);
const mine = !!(u && u.customData && u.customData.createdBy === e.LABEL);
print('exists=' + (u ? 1 : 0));
if (mine) print('label=1');
if (e.DO === 'create' && !u) {
  ext.createUser({ user: e.NAME, roles: [{ role: 'read', db: 'admin' }], customData: { createdBy: e.LABEL } });
  print('created=1');
}
if (e.DO === 'drop' && mine) { ext.dropUser(e.NAME); print('dropped=1'); }`

const pktPrepMongoScript = `IFS= read -r PW || true
C=$(command -v mongosh) || { echo "no mongosh on this node"; exit 127; }
export DBCANVAS_PW="$PW"; unset PW
exec "$C" --quiet --host 127.0.0.1 --port "$P" --eval "$JS"
`

// What a Kerberos login needs on the server (its keytab) and on the client (kinit and
// the realm's krb5.conf). Checked only.
const pktPrepKeytabScript = `if [ -s "$KT" ]; then echo keytab=1; else echo keytab=0; fi
`

const pktPrepClientKrbScript = `if command -v kinit >/dev/null 2>&1; then echo kinit=1; else echo kinit=0; fi
if grep -qs default_realm /etc/krb5.conf; then echo krb5conf=1; else echo krb5conf=0; fi
`

// pktPrepKV reads key=value lines.
func pktPrepKV(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if k, v, ok := strings.Cut(l, "="); ok && k != "" && !strings.ContainsAny(k, " \t") {
			if _, seen := m[k]; !seen {
				m[k] = v
			}
		}
	}
	return m
}

// pktPrepPassword is a generated password: letters and digits, with each class present,
// so the Samba DC's complexity rule takes it and no shell, SQL or LDIF needs quoting.
func pktPrepPassword() string {
	const lower, upper, digit = "abcdefghijkmnpqrstuvwxyz", "ABCDEFGHJKLMNPQRSTUVWXYZ", "23456789"
	all := lower + upper + digit
	pick := func(set string) byte {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			panic(err)
		}
		return set[n.Int64()]
	}
	b := []byte{'P', 'k', 't', '-', pick(upper), pick(lower), pick(digit)}
	for len(b) < 22 {
		b = append(b, pick(all))
	}
	return string(b)
}

// pktPrepCheckUser says why a user cannot be prepared, "" when it can.
func pktPrepCheckUser(u string) string {
	if !pktPrepUserRe.MatchString(u) {
		return "a user is a letter then up to 31 letters, digits, dots, dashes or underscores"
	}
	if pktPrepReserved[strings.ToLower(u)] || strings.HasPrefix(strings.ToLower(u), "svc-") {
		return fmt.Sprintf("%s is an account of the stack itself: prepare another (pkt-user01)", u)
	}
	return ""
}

// ---------------------------------------------------------------- the plan, pure

// pktPrepare checks (mode "check"), creates (mode "create") or removes (mode "cleanup")
// what the login needs. It runs every script through exec.
func pktPrepare(ctx context.Context, e pktPrepEnv, mode string, exec pktPrepExec) pktPrepResult {
	res := pktPrepResult{Recipe: e.Recipe, StackID: e.StackID, Engine: e.Engine, Auth: e.Auth, User: e.User,
		LoginUser: e.User, Items: []pktPrepItem{}, Notes: append([]string(nil), e.Notes...)}
	if e.Server != nil {
		res.Server = e.Server.Label
	}
	if e.Dir != nil {
		res.Directory = e.Dir.Label
	}
	newPW := ""
	if mode == "create" {
		newPW = pktPrepPassword()
	}
	// mask hides every secret this call holds in what a node answered.
	mask := func(s string) string {
		for _, sec := range []string{newPW, e.DBAdminPW, e.DirAdminPW} {
			s = pktMaskSecret(s, sec)
		}
		return lastLines(s, 300)
	}
	run := func(n *pktPrepNode, script string, env []string, stdin []byte) (map[string]string, error) {
		out, err := exec(ctx, n, script, env, stdin)
		if err != nil {
			return pktPrepKV(out), fmt.Errorf("%s", mask(err.Error()))
		}
		return pktPrepKV(out), nil
	}
	// Items are kept by pointer while they are worked on: a pointer into res.Items would
	// go stale when the slice grows.
	var items []*pktPrepItem
	add := func(it pktPrepItem) *pktPrepItem {
		items = append(items, &it)
		return &it
	}
	done := func() pktPrepResult {
		for _, it := range items {
			res.Items = append(res.Items, *it)
		}
		pktPrepFinish(&res)
		return res
	}
	on := func(n *pktPrepNode, it pktPrepItem) pktPrepItem {
		if n != nil {
			it.Node, it.NodeID = n.Label, n.ID
		}
		return it
	}
	for _, p := range e.Problems {
		add(pktPrepItem{ID: "server-config", What: "the path", State: "cannot", Note: p})
	}
	if len(e.Problems) > 0 || e.Server == nil || e.Dir == nil {
		return done()
	}

	// 1. Check.
	label := "LABEL=" + pktPrepLabel
	var dirEnv []string
	var dirScript string
	var dirStdin = func(pw string) []byte { return []byte(pw + "\n") }
	if e.DirType == "sambaad" {
		dirScript = pktPrepSambaScript
		dirEnv = []string{"U=" + e.User, label}
		if e.Auth == "kerberos" && e.Service != "" && e.ServerFQDN != "" {
			dirEnv = append(dirEnv, "SPN="+e.Service+"/"+e.ServerFQDN)
		}
	} else {
		dirScript = pktPrepLDAPScript
		dirEnv = []string{"U=" + e.User, label, "ADMIN_DN=" + e.DirAdminDN, "BASE=" + e.DirBase}
		dirStdin = func(pw string) []byte { return []byte(e.DirAdminPW + "\n" + pw + "\n") }
	}
	dirWhat := "directory user " + e.User
	if e.Auth == "kerberos" {
		dirWhat = "Kerberos principal " + e.User
		if e.Realm != "" {
			dirWhat += "@" + e.Realm
		}
	}
	dirKV, dirErr := run(e.Dir, dirScript, append(dirEnv, "DO=check"), dirStdin(""))
	dirItem := add(on(e.Dir, pktPrepItem{ID: "directory-user", What: dirWhat}))
	switch {
	case dirErr != nil:
		dirItem.State, dirItem.Note = "error", dirErr.Error()
	case dirKV["exists"] == "1":
		dirItem.State, dirItem.ByPackets = "ok", dirKV["label"] == "1"
		if !dirItem.ByPackets {
			dirItem.Note = "exists, not created by Packets: type its password in the action"
		} else {
			dirItem.Note = "created by Packets; Create sets a new password"
		}
	default:
		dirItem.State, dirItem.Creatable = "missing", true
	}
	if e.Realm == "" && dirKV["realm"] != "" {
		e.Realm = dirKV["realm"]
	}
	if e.Engine == pktEngineMongoDB && e.Auth == "kerberos" {
		res.LoginUser = e.User + "@" + e.Realm
	}

	// The database account, and the server's own configuration for the login.
	dbName := e.User
	if e.Engine == pktEngineMongoDB && e.Auth == "kerberos" {
		dbName = res.LoginUser
	}
	db := pktPrepDB{e: e, name: dbName, run: run}
	dbKV, dbErr := db.do("check", "")
	dbItem := add(on(e.Server, pktPrepItem{ID: "db-account", What: db.what()}))
	cfgItem := add(on(e.Server, pktPrepItem{ID: "server-config", What: db.configWhat()}))
	switch {
	case dbErr != nil:
		dbItem.State, dbItem.Note = "error", dbErr.Error()
		cfgItem.State, cfgItem.Note = "error", "could not be read: "+dbErr.Error()
	default:
		if why := db.configProblem(dbKV); why != "" {
			cfgItem.State, cfgItem.Note = "cannot", why
		} else {
			cfgItem.State = "ok"
		}
		mapped, why := db.mapped(dbKV)
		switch {
		case dbKV["exists"] != "1":
			dbItem.State, dbItem.Creatable = "missing", true
			if ro := db.readOnly(dbKV); ro != "" {
				dbItem.State, dbItem.Creatable, dbItem.Note = "cannot", false, ro
			}
		case !mapped:
			dbItem.State, dbItem.Note = "cannot", why
		default:
			dbItem.State = "ok"
		}
		dbItem.ByPackets = dbKV["label"] == "1"
		if dbItem.State == "ok" && !dbItem.ByPackets {
			dbItem.Note = "exists, not created by Packets"
		}
	}
	if e.Scope == "primary" && e.PrimaryFQDN != "" && e.ServerFQDN != "" && e.PrimaryFQDN != e.ServerFQDN && dbItem.State == "missing" {
		dbItem.State, dbItem.Creatable = "cannot", false
		dbItem.Note = fmt.Sprintf("this cluster's accounts are made on its primary, %s, which is not on this path: propose the path to it", e.PrimaryFQDN)
	}

	// Kerberos: the server's keytab and service principal, the client's tools.
	if e.Auth == "kerberos" {
		kt := add(on(e.Server, pktPrepItem{ID: "keytab", What: "keytab " + e.KeytabPath}))
		if kv, err := run(e.Server, pktPrepKeytabScript, []string{"KT=" + e.KeytabPath}, []byte("\n")); err != nil {
			kt.State, kt.Note = "error", err.Error()
		} else if kv["keytab"] == "1" {
			kt.State = "ok"
		} else {
			kt.State, kt.Note = "cannot", "no keytab: turn on Kerberos for "+e.Server.Label+" in the design and deploy it again"
		}
		spn := add(on(e.Dir, pktPrepItem{ID: "service-principal", What: "service principal " + e.Service + "/" + e.ServerFQDN}))
		switch {
		case dirErr != nil:
			spn.State, spn.Note = "error", dirErr.Error()
		case dirKV["spn"] == "1":
			spn.State = "ok"
		default:
			spn.State, spn.Note = "cannot", "the Samba DC has no "+e.Service+"/"+e.ServerFQDN+": deploy "+e.Server.Label+" again with Kerberos on"
		}
		if e.Client != nil {
			cl := add(on(e.Client, pktPrepItem{ID: "client-kerberos", What: "kinit and the realm's krb5.conf"}))
			if kv, err := run(e.Client, pktPrepClientKrbScript, nil, []byte("\n")); err != nil {
				cl.State, cl.Note = "error", err.Error()
			} else if kv["kinit"] == "1" && kv["krb5conf"] == "1" {
				cl.State = "ok"
			} else {
				var miss []string
				if kv["kinit"] != "1" {
					miss = append(miss, "kinit (krb5-user or krb5-workstation)")
				}
				if kv["krb5conf"] != "1" {
					miss = append(miss, "/etc/krb5.conf with the realm (the Samba DC's krb5.conf download)")
				}
				cl.State, cl.Note = "cannot", e.Client.Label+" lacks "+strings.Join(miss, " and ")
			}
		}
	}

	// 2. Create or remove.
	switch mode {
	case "create":
		if dirItem.State == "error" || dbItem.State == "error" {
			break
		}
		if cfgItem.State != "ok" {
			res.Notes = append(res.Notes, "nothing was created: "+e.Server.Label+" cannot take the login until its configuration is fixed")
			break
		}
		setPW := dirItem.State == "missing" || dirItem.ByPackets
		pw := ""
		if setPW {
			pw = newPW
		}
		if dirItem.State == "missing" || dirItem.ByPackets {
			kv, err := run(e.Dir, dirScript, append(dirEnv, "DO=create"), dirStdin(pw))
			switch {
			case err != nil:
				dirItem.State, dirItem.Note = "error", err.Error()
			case kv["created"] == "1":
				dirItem.State, dirItem.ByPackets, dirItem.Creatable, dirItem.Note = "created", true, false, ""
				res.Password = pw
			case kv["password"] == "1":
				dirItem.State, dirItem.Note = "reset", "created by Packets earlier: its password is new"
				res.Password = pw
			}
		}
		if dirItem.State == "error" || dbItem.State != "missing" {
			break
		}
		if _, err := db.do("create", dbKV["plugin"]); err != nil {
			dbItem.State, dbItem.Note = "error", err.Error()
		} else {
			dbItem.State, dbItem.ByPackets, dbItem.Creatable, dbItem.Note = "created", true, false, ""
		}
	case "cleanup":
		// The account first, then the user it is mapped to.
		if dbItem.ByPackets && (dbItem.State == "ok" || dbItem.State == "cannot") {
			if _, err := db.do("drop", ""); err != nil {
				dbItem.State, dbItem.Note = "error", err.Error()
			} else {
				dbItem.State, dbItem.ByPackets, dbItem.Note = "removed", false, ""
			}
		} else if dbItem.State == "ok" {
			dbItem.State = "kept"
		}
		if dirItem.ByPackets && dirItem.State == "ok" {
			kv, err := run(e.Dir, dirScript, append(dirEnv, "DO=drop"), dirStdin(""))
			switch {
			case err != nil:
				dirItem.State, dirItem.Note = "error", err.Error()
			case kv["dropped"] == "1":
				dirItem.State, dirItem.ByPackets, dirItem.Note = "removed", false, ""
			}
		} else if dirItem.State == "ok" {
			dirItem.State = "kept"
		}
	}
	return done()
}

// pktPrepFinish counts what is missing and what cleanup would remove.
func pktPrepFinish(res *pktPrepResult) {
	res.Ready, res.Missing, res.Removable = true, 0, nil
	for _, it := range res.Items {
		switch it.State {
		case "ok", "created", "reset", "kept", "removed":
		default:
			res.Ready = false
		}
		if it.State == "missing" {
			res.Missing++
		}
		if it.ByPackets {
			res.Removable = append(res.Removable, it.What+" on "+it.Node)
		}
	}
	// After a cleanup what was removed is missing again: the recipe is not ready.
	for _, it := range res.Items {
		if it.State == "removed" {
			res.Ready = false
		}
	}
}

// pktPrepDB is the database account of one engine.
type pktPrepDB struct {
	e    pktPrepEnv
	name string
	run  func(n *pktPrepNode, script string, env []string, stdin []byte) (map[string]string, error)
}

func (d pktPrepDB) what() string {
	switch d.e.Engine {
	case pktEngineMySQL:
		return fmt.Sprintf("MySQL account '%s'@'%%' (authentication_ldap)", d.name)
	case pktEnginePostgres:
		return fmt.Sprintf("PostgreSQL role %q LOGIN", d.name)
	case pktEngineMongoDB:
		return fmt.Sprintf("MongoDB user %s on $external", d.name)
	}
	return "database account " + d.name
}

func (d pktPrepDB) configWhat() string {
	switch {
	case d.e.Engine == pktEngineMySQL:
		return "the authentication_ldap plugin"
	case d.e.Engine == pktEnginePostgres && d.e.Auth == "kerberos":
		return "a pg_hba gss line"
	case d.e.Engine == pktEnginePostgres:
		return "a pg_hba ldap line"
	case d.e.Engine == pktEngineMongoDB && d.e.Auth == "kerberos":
		return "the GSSAPI mechanism"
	case d.e.Engine == pktEngineMongoDB:
		return "the PLAIN mechanism (LDAP)"
	}
	return "the server's directory settings"
}

// configProblem says what in the server's configuration stops the login, "" for nothing.
func (d pktPrepDB) configProblem(kv map[string]string) string {
	redeploy := " on " + d.e.Server.Label + ": turn on " + map[string]string{"ldap": "LDAP", "kerberos": "Kerberos"}[d.e.Auth] +
		" for it in the design and deploy it again"
	switch d.e.Engine {
	case pktEngineMySQL:
		if !strings.Contains(kv["plugin"], "authentication_ldap") {
			return "no authentication_ldap plugin is active" + redeploy
		}
	case pktEnginePostgres:
		k := "hba_ldap"
		if d.e.Auth == "kerberos" {
			k = "hba_gss"
		}
		if kv[k] == "" || kv[k] == "0" {
			return "pg_hba.conf has no " + strings.TrimPrefix(k, "hba_") + " line" + redeploy
		}
	case pktEngineMongoDB:
		m := "PLAIN"
		if d.e.Auth == "kerberos" {
			m = "GSSAPI"
		}
		if !strings.Contains(","+kv["mechs"]+",", ","+m+",") {
			return "authenticationMechanisms has no " + m + redeploy
		}
	}
	return ""
}

// mapped says whether an existing account logs in through the directory or Kerberos.
func (d pktPrepDB) mapped(kv map[string]string) (bool, string) {
	switch d.e.Engine {
	case pktEngineMySQL:
		if !strings.HasPrefix(kv["account"], "authentication_ldap") {
			return false, fmt.Sprintf("'%s'@'%%' exists with %s, not an LDAP plugin: drop it or prepare another user", d.name, pktOr(kv["account"], "another plugin"))
		}
	case pktEnginePostgres:
		if kv["account"] != "login" {
			return false, fmt.Sprintf("role %q exists and cannot log in (NOLOGIN)", d.name)
		}
	}
	return true, ""
}

// readOnly says why the account cannot be made on this server, "" when it can.
func (d pktPrepDB) readOnly(kv map[string]string) string {
	switch d.e.Engine {
	case pktEngineMySQL:
		if kv["readonly"] == "1" {
			return d.e.Server.Label + " is read-only (a replica): make the account on the primary, or propose the path to it"
		}
	case pktEnginePostgres:
		if kv["readonly"] == "1" {
			return d.e.Server.Label + " is a standby: make the role on the leader, or propose the path to it"
		}
	case pktEngineMongoDB:
		if kv["primary"] == "0" {
			return d.e.Server.Label + " is not the primary: make the user on the primary, or propose the path to it"
		}
	}
	return ""
}

// do runs the engine's script: check, create or drop. plugin is the active LDAP plugins
// a check reported (MySQL's create picks one).
func (d pktPrepDB) do(what, plugin string) (map[string]string, error) {
	e := d.e
	stdin := []byte(e.DBAdminPW + "\n")
	port := fmt.Sprint(e.DBPort)
	switch e.Engine {
	case pktEngineMySQL:
		q := pktPrepMySQLSQL(what, d.name, plugin)
		return d.run(e.Server, pktPrepMySQLScript, []string{"P=" + port, "AU=" + e.DBAdminUser, "Q=" + q}, stdin)
	case pktEnginePostgres:
		q := pktPrepPostgresSQL(what, d.name)
		return d.run(e.Server, pktPrepPostgresScript, []string{"P=" + port, "AU=" + e.DBAdminUser, "Q=" + q}, stdin)
	case pktEngineMongoDB:
		return d.run(e.Server, pktPrepMongoScript, []string{"P=" + port, "AU=" + e.DBAdminUser, "JS=" + pktPrepMongoJS,
			"NAME=" + d.name, "LABEL=" + pktPrepLabel, "DO=" + what}, stdin)
	}
	return nil, fmt.Errorf("no database account for engine %q", e.Engine)
}

// pktPrepMySQLSQL is the SQL of a MySQL step. The name is checked by pktPrepUserRe, so it
// is written between quotes as it is.
func pktPrepMySQLSQL(what, name, plugin string) string {
	acct := "'" + name + "'@'%'"
	switch what {
	case "create":
		p := "authentication_ldap_simple"
		if !strings.Contains(plugin, "authentication_ldap_simple") && strings.Contains(plugin, "authentication_ldap_sasl") {
			p = "authentication_ldap_sasl"
		}
		return "CREATE USER " + acct + " IDENTIFIED WITH " + p + " COMMENT '" + pktPrepLabel + "'"
	case "drop":
		return "DROP USER " + acct
	}
	return "SELECT CONCAT('plugin=', IFNULL((SELECT GROUP_CONCAT(PLUGIN_NAME) FROM INFORMATION_SCHEMA.PLUGINS WHERE PLUGIN_NAME LIKE 'authentication_ldap%' AND PLUGIN_STATUS = 'ACTIVE'), ''));\n" +
		"SELECT 'exists=1' FROM mysql.user WHERE user = '" + name + "' AND host = '%';\n" +
		"SELECT CONCAT('account=', plugin) FROM mysql.user WHERE user = '" + name + "' AND host = '%';\n" +
		"SELECT 'label=1' FROM INFORMATION_SCHEMA.USER_ATTRIBUTES WHERE USER = '" + name + "' AND HOST = '%' AND ATTRIBUTE LIKE '%" + pktPrepLabel + "%';\n" +
		"SELECT CONCAT('readonly=', IF(@@global.read_only OR @@global.super_read_only, 1, 0));"
}

// pktPrepPostgresSQL is the SQL of a PostgreSQL step: one statement whose one value holds
// every line, since psql -c shows only the last result of several.
func pktPrepPostgresSQL(what, name string) string {
	role := `"` + name + `"`
	switch what {
	case "create":
		return "CREATE ROLE " + role + " LOGIN; COMMENT ON ROLE " + role + " IS '" + pktPrepLabel + "'"
	case "drop":
		return "DROP ROLE " + role
	}
	lit := "'" + name + "'"
	return "SELECT 'hba_ldap=' || (SELECT count(*) FROM pg_hba_file_rules WHERE auth_method = 'ldap')" +
		" || E'\\nhba_gss=' || (SELECT count(*) FROM pg_hba_file_rules WHERE auth_method = 'gss')" +
		" || E'\\nexists=' || (SELECT count(*) FROM pg_roles WHERE rolname = " + lit + ")" +
		" || E'\\naccount=' || coalesce((SELECT CASE WHEN rolcanlogin THEN 'login' ELSE 'nologin' END FROM pg_roles WHERE rolname = " + lit + "), '')" +
		" || E'\\nlabel=' || CASE WHEN coalesce((SELECT shobj_description(oid, 'pg_authid') FROM pg_roles WHERE rolname = " + lit + "), '') = '" + pktPrepLabel + "' THEN 1 ELSE 0 END" +
		" || E'\\nreadonly=' || CASE WHEN pg_is_in_recovery() THEN 1 ELSE 0 END"
}

// ---------------------------------------------------------------- the stack

// pktPrepResolve turns a request into the environment prepare works in: the recipe, the
// path proposed on the stack, and the nodes and credentials of its client, server and
// directory. It refuses a recipe without a directory or Kerberos login and a node that is
// not on the stack picked.
func (a *App) pktPrepResolve(ctx context.Context, body pktPrepBody) (pktPrepEnv, int, error) {
	var e pktPrepEnv
	rc, err := pktLoadRecipe(body.Recipe)
	if err != nil {
		return e, http.StatusNotFound, err
	}
	if rc.Action == nil || (rc.Action.Auth != "ldap" && rc.Action.Auth != "kerberos") {
		return e, http.StatusBadRequest, fmt.Errorf("%s logs in with the engine's own accounts: there is nothing to prepare", rc.File)
	}
	e.Recipe, e.Auth = rc.File, rc.Action.Auth
	e.User = strings.TrimSpace(body.User)
	if e.User == "" {
		e.User = pktPrepDefaultUser
	}
	if why := pktPrepCheckUser(e.User); why != "" {
		return e, http.StatusBadRequest, fmt.Errorf("%s", why)
	}
	st, err := a.store.GetStack(body.StackID)
	if err != nil {
		return e, http.StatusNotFound, fmt.Errorf("stack %d not found", body.StackID)
	}
	e.StackID = st.ID
	doc := buildDoc(st)
	include := body.Include
	if len(include) == 0 {
		include = rc.Path.Include
	}
	addr := map[string]string{}
	for ip, h := range a.pktStackHosts(ctx, []int64{st.ID}) {
		addr[h.NodeID] = ip
	}
	plan, err := pktProposePath(st.ID, doc, body.From, body.To, include, addr)
	if err != nil {
		return e, http.StatusBadRequest, err
	}
	nodes := map[string]designNode{}
	for _, n := range doc.Nodes {
		nodes[n.ID] = n
	}
	pnode := func(t *pktPathTap) *pktPrepNode {
		if t == nil || t.StackID != st.ID {
			return nil
		}
		return &pktPrepNode{StackID: st.ID, ID: t.NodeID, Label: t.Label, Type: t.Type}
	}
	client := pktPlanHasRole(plan, pktPathClient)
	server := pktPlanHasRole(plan, pktPathServer)
	dirRole := pktPathDirectory
	if e.Auth == "kerberos" {
		dirRole = pktPathKDC
	}
	dir := pktPlanHasRole(plan, dirRole)
	e.Client, e.Server, e.Dir = pnode(client), pnode(server), pnode(dir)
	if e.Server == nil {
		e.Problems = append(e.Problems, "the path has no database server")
		return e, 0, nil
	}
	e.Engine = server.Engine
	known := false
	for _, en := range rc.Engines {
		known = known || en == e.Engine
	}
	if !known {
		e.Problems = append(e.Problems, fmt.Sprintf("%s is for %s; %s speaks %s", rc.File, strings.Join(rc.Engines, ", "), server.Label, pktOr(e.Engine, "no database protocol")))
		return e, 0, nil
	}
	if e.Dir == nil {
		if e.Auth == "kerberos" {
			e.Problems = append(e.Problems, server.Label+" does not log in with Kerberos, or the stack has no Samba AD DC: turn on Kerberos for it in the design and deploy it again")
		} else {
			e.Problems = append(e.Problems, server.Label+" does not authenticate against a directory: turn on LDAP for it in the design (Intranet or Samba AD DC) and deploy it again")
		}
		return e, 0, nil
	}
	for _, t := range []*pktPathTap{client, server, dir} {
		if t != nil && !t.Running {
			e.Problems = append(e.Problems, t.Label+" is not running")
		}
	}
	if len(e.Problems) > 0 {
		return e, 0, nil
	}
	if len(plan.Taps) > 0 && pktPlanHasRole(plan, pktPathProxy) != nil {
		e.Notes = append(e.Notes, "the account is made on "+server.Label+", the first server behind the proxy")
	}

	// The database administrator, the server's directory settings.
	_, _, _, au, apw, err := a.resolveClassicNodeCreds(st, server.NodeID)
	if err != nil {
		e.Problems = append(e.Problems, server.Label+": "+err.Error())
		return e, 0, nil
	}
	e.DBAdminUser, e.DBAdminPW = au, apw
	e.DBPort = map[string]int{pktEngineMySQL: 3306, pktEnginePostgres: 5432, pktEngineMongoDB: 27017}[e.Engine]
	if server.Port > 0 {
		e.DBPort = server.Port
	}
	var da dirAuthInfo
	if dep, err := a.store.GetDeployment(st.ID, server.NodeID); err == nil && len(dep.Config) > 0 {
		var cfg struct {
			DirAuth dirAuthInfo `json:"dirAuth"`
		}
		if json.Unmarshal(dep.Config, &cfg) == nil {
			da = cfg.DirAuth
		}
	}
	e.ServerFQDN, e.Scope, e.PrimaryFQDN = da.NodeFQDN, da.Scope, da.PrimaryFQDN
	if e.ServerFQDN == "" {
		e.ServerFQDN = fqdnOf(stackHostnames(doc)[server.NodeID], envOr("DOMAIN", "example.net"))
	}
	if e.Auth == "kerberos" {
		e.Service, e.KeytabPath = "postgres", pgKeytabPath(nodes[server.NodeID].OS)
		if e.Engine == pktEngineMongoDB {
			e.Service, e.KeytabPath = "mongodb", "/etc/mongod.keytab"
		}
	}

	// The directory.
	e.DirType = nodes[dir.NodeID].Type
	ddep, err := a.store.GetDeployment(st.ID, dir.NodeID)
	if err != nil {
		e.Problems = append(e.Problems, dir.Label+" is not deployed")
		return e, 0, nil
	}
	switch e.DirType {
	case "sambaad":
		var cfg sambaConfig
		json.Unmarshal(ddep.Config, &cfg)
		e.Realm = strings.ToUpper(cfg.Realm)
	case "intranet":
		if e.Auth == "kerberos" {
			e.Problems = append(e.Problems, "Kerberos tickets come from a Samba AD DC, and "+dir.Label+" is an Intranet")
			return e, 0, nil
		}
		var sec nodeSecrets
		json.Unmarshal(ddep.Secrets, &sec)
		e.DirAdminDN, e.DirAdminPW, e.DirBase = sec.LDAPAdminDN, sec.LDAPAdminPassword, sec.BaseDN
	default:
		e.Problems = append(e.Problems, dir.Label+" is a "+e.DirType+" node, not a directory prepare can add a user to")
	}
	return e, 0, nil
}

// pktPrepNodeExec is the exec prepare uses on a real stack: the node exec of actions, with
// a minute and a half per script.
func (a *App) pktPrepNodeExec(ctx context.Context, n *pktPrepNode, script string, env []string, stdin []byte) (string, error) {
	res, err := a.pktNodeExec(ctx, n.StackID, n.ID, script, env, stdin, 90*time.Second)
	out := qrQuietSSH(res.Stdout)
	if err != nil {
		return out, err
	}
	if res.Code != 0 {
		msg := strings.TrimSpace(qrQuietSSH(res.Stderr))
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit status %d", res.Code)
		}
		return out, fmt.Errorf("%s: %s", n.Label, msg)
	}
	return out, nil
}

func (a *App) pktPrepHandle(w http.ResponseWriter, r *http.Request, cleanup bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var body pktPrepBody
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.StackID == 0 || strings.TrimSpace(body.From) == "" || strings.TrimSpace(body.To) == "" || strings.TrimSpace(body.Recipe) == "" {
		writeErr(w, http.StatusBadRequest, "recipe, stackId, from and to are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	env, code, err := a.pktPrepResolve(ctx, body)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	mode := "check"
	if cleanup {
		mode = "cleanup"
	} else if body.Create {
		mode = "create"
	}
	res := pktPrepare(ctx, env, mode, a.pktPrepNodeExec)
	// The answer may hold the password: no cache keeps it.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

// handlePktPrepare answers POST /api/pktinspect/prepare.
func (a *App) handlePktPrepare(w http.ResponseWriter, r *http.Request) { a.pktPrepHandle(w, r, false) }

// handlePktPrepareCleanup answers POST /api/pktinspect/prepare/cleanup.
func (a *App) handlePktPrepareCleanup(w http.ResponseWriter, r *http.Request) {
	a.pktPrepHandle(w, r, true)
}
