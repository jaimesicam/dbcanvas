package main

// Database Explorer — "access denied": what the account has on the object it was refused, and who
// else has it. And MongoDB's duplicate key, whose error carries the key to read the document by.
//
// The questions are asked as the session's own account (dexSessionPeer), since another one's
// privileges would explain nothing. Only what bears on the refusal is said, and never a password
// or a hash of one.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// ---------------------------------------------------------------- PostgreSQL

var (
	dexPGDeniedRe = regexp.MustCompile(`permission denied for (\w[\w -]*?) "?([^"]+?)"?(?: of (?:relation|table) "?([^"]+?)"?)?$`)
	dexPGOwnerRe  = regexp.MustCompile(`must be owner of (\w[\w -]*?) "?([^"]+?)"?$`)
	dexPGRoleRe   = regexp.MustCompile(`(?i)^\s*SET\s+(?:SESSION\s+)?ROLE\s*(?:=|TO\s)?\s*['"]?([^'";]+?)['"]?\s*;?\s*$`)
	dexPGCreateRe = regexp.MustCompile(`permission denied to (create|alter|drop|rename) (database|role|user)`)
)

// dexPGKind is one kind of object: where it is, its privileges, and the function that says whether
// an account has one.
type dexPGKind struct {
	from  string // the object by its {name}: oid, label, owner, acl
	has   string
	privs string
}

const dexPGIn = `ORDER BY strpos({stmt}, lower(n.nspname || '.')) > 0 DESC, `

var dexPGKinds = func() map[string]dexPGKind {
	rel := func(kinds, acl, has, privs string) dexPGKind {
		return dexPGKind{`SELECT c.oid, c.oid::regclass::text AS label, c.relowner AS owner, coalesce(c.relacl, acldefault('` + acl + `', c.relowner)) AS acl
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relname = {name} AND c.relkind IN (` + kinds + `) ` + dexPGIn + `pg_table_is_visible(c.oid) DESC LIMIT 1`, has, privs}
	}
	table := rel("'r', 'p', 'v', 'm', 'f'", "r", "has_table_privilege", "SELECT INSERT UPDATE DELETE TRUNCATE REFERENCES TRIGGER")
	fn := dexPGKind{`SELECT p.oid, p.oid::regprocedure::text AS label, p.proowner AS owner, coalesce(p.proacl, acldefault('f', p.proowner)) AS acl
			FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE p.proname = {name} ` + dexPGIn + `has_function_privilege({who}, p.oid, 'EXECUTE'), pg_function_is_visible(p.oid) DESC LIMIT 1`, "has_function_privilege", "EXECUTE"}
	return map[string]dexPGKind{
		"table": table, "view": table, "materialized view": table, "foreign table": table, "relation": table,
		"sequence": rel("'S'", "s", "has_sequence_privilege", "USAGE SELECT UPDATE"),
		"function": fn, "procedure": fn, "routine": fn, "aggregate": fn,
		"schema": {`SELECT n.oid, quote_ident(n.nspname) AS label, n.nspowner AS owner, coalesce(n.nspacl, acldefault('n', n.nspowner)) AS acl FROM pg_namespace n WHERE n.nspname = {name}`,
			"has_schema_privilege", "USAGE CREATE"},
		"database": {`SELECT d.oid, quote_ident(d.datname) AS label, d.datdba AS owner, coalesce(d.datacl, acldefault('d', d.datdba)) AS acl FROM pg_database d WHERE d.datname = {name}`,
			"has_database_privilege", "CONNECT CREATE TEMPORARY"},
	}
}()

// dexHelpAccessPG says what who has on the object of a "permission denied", what it lacks, and who
// has been granted what. who is the role in force, "" for the account itself.
func dexHelpAccessPG(ctx context.Context, h *dexErrorHelp, r *dexReader, in dexErrorRequest, who string) {
	h.Title, h.Page = "What this account may do", "schema"
	lit := func(s string) string { return dexQuoteLiteral(dexPostgres, s) }
	role := "current_user"
	if who != "" {
		role = lit(who)
	}
	acc := r.one(ctx, "SELECT rolname, rolsuper, rolcreatedb, rolcreaterole FROM pg_roles WHERE rolname = "+role)
	if len(acc) == 4 {
		h.say("The account is %s.", acc[0])
	}
	yes := func(s string) bool { return strings.HasPrefix(s, "t") }
	if m := dexPGCreateRe.FindStringSubmatch(in.Error.Message); m != nil && len(acc) == 4 {
		attr, has := "CREATEROLE", yes(acc[3])
		if m[2] == "database" {
			attr, has = "CREATEDB", yes(acc[2])
		}
		if has {
			h.say("It has %s, so this is refused for this %s in particular.", attr, m[2])
		} else {
			h.say("It takes the attribute %s, or a superuser. This account has neither.", attr)
		}
		return
	}
	m, owner := dexPGDeniedRe.FindStringSubmatch(in.Error.Message), false
	if m == nil {
		if m = dexPGOwnerRe.FindStringSubmatch(in.Error.Message); m == nil {
			return
		}
		m, owner = append(m, ""), true
	}
	kind, name, column := m[1], m[2], ""
	if kind == "column" {
		if kind, name, column = "table", m[3], m[2]; name == "" {
			return
		}
	}
	k, ok := dexPGKinds[kind]
	if !ok {
		return
	}
	// A message names no schema; the statement often does, and otherwise the search path decides.
	if i := strings.LastIndexByte(name, '.'); i >= 0 && !strings.Contains(kind, "schema") && kind != "database" {
		name = name[i+1:]
	}
	if i := strings.IndexByte(name, '('); i > 0 && k.has == "has_function_privilege" {
		name = name[:i]
	}
	from := strings.NewReplacer("{name}", lit(name), "{who}", role, "{stmt}", lit(strings.ToLower(strings.ReplaceAll(in.Statement, `"`, "")))).Replace(k.from)
	list := "ARRAY['" + strings.Join(strings.Fields(k.privs), "', '") + "']"
	x := r.one(ctx, fmt.Sprintf(`SELECT o.label, pg_get_userbyid(o.owner), coalesce(string_agg(p, ', ' ORDER BY i) FILTER (WHERE %[1]s(%[2]s, o.oid, p)), ''),
		coalesce(string_agg(p, ', ' ORDER BY i) FILTER (WHERE NOT %[1]s(%[2]s, o.oid, p)), '') FROM (%[3]s) o CROSS JOIN unnest(%[4]s) WITH ORDINALITY u(p, i) GROUP BY 1, 2`, k.has, role, from, list))
	if len(x) != 4 {
		h.say("The %s %s was not found by this account in this database.", kind, name)
		return
	}
	switch {
	case owner:
		h.say("Only the owner of %s may do this: %s, a member of that role, or a superuser.", x[0], x[1])
	case x[2] == "":
		h.say("It has no privilege on the %s %s. It belongs to %s.", kind, x[0], x[1])
	case x[3] == "":
		h.say("It has every privilege on the %s %s itself, so the refusal is about something the statement reaches through it.", kind, x[0])
	default:
		h.say("On the %s %s it has %s and not %s. It belongs to %s.", kind, x[0], x[2], x[3], x[1])
	}
	if k.has == "has_table_privilege" {
		cols := "SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum) FROM (" + from + ") o JOIN pg_attribute a ON a.attrelid = o.oid AND a.attnum > 0 AND NOT a.attisdropped WHERE "
		for _, p := range []string{"SELECT", "INSERT", "UPDATE"} {
			if !slices.Contains(strings.Split(x[3], ", "), p) {
				continue
			}
			if c := r.val(ctx, cols+"has_column_privilege("+role+", o.oid, a.attnum, '"+p+"')"); c != "" {
				h.say("%s is granted on these columns only: %s. A statement that names another column, or *, is refused.", p, c)
			}
		}
		if column != "" {
			h.say("The refused column is %s.", column)
		}
	}
	q := `SELECT CASE x.grantee WHEN 0 THEN 'everyone (PUBLIC)' ELSE pg_get_userbyid(x.grantee)::text END AS grantee, string_agg(x.privilege_type, ', ' ORDER BY x.privilege_type) AS privileges
		FROM (` + from + `) o CROSS JOIN LATERAL aclexplode(o.acl) x GROUP BY 1 ORDER BY 1`
	dexHelpRows(ctx, h, r, "Who may use "+x[0], q)
}

// dexSessRole is the role a SET ROLE put in force in the session, "" when there is none.
func dexSessRole(s *dexSession) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.changes {
		if m := dexPGRoleRe.FindStringSubmatch(c.Setup); m != nil && !strings.EqualFold(m[1], "none") {
			return m[1]
		}
	}
	return ""
}

// ---------------------------------------------------------------- MongoDB

var (
	dexMGDeniedRe = regexp.MustCompile(`not authorized on (\S+) to execute command \{ (\w+): (?:"([^"]*)")?`)
	dexMGDupRe    = regexp.MustCompile(`(?s)collection: ([^\s]+)(?: index: (\S+))?.*?dup key: (\{.*\})`)
)

// dexMGNeeds is the action a command asks for, where it is not the command's own name.
var dexMGNeeds = map[string]string{"aggregate": "find", "count": "find", "distinct": "find", "getMore": "find", "delete": "remove",
	"createIndexes": "createIndex", "dropIndexes": "dropIndex", "create": "createCollection", "drop": "dropCollection", "findAndModify": "update",
	"listCollections": "listCollections", "usersInfo": "viewUser", "currentOp": "inprog", "killOp": "killop"}

// dexMGActionsOn is what an account's privileges let it do on a namespace, or on the cluster
// itself when coll and db are "".
func dexMGActionsOn(u dexMGUser, db, coll string) (actions []string, all bool) {
	seen := map[string]bool{}
	for _, p := range u.Privileges {
		r := p.Resource
		hit := r.AnyResource || r.Cluster && db == ""
		if r.DB != nil && r.Collection != nil && db != "" {
			// "" is any collection but a system one, which has to be named.
			hit = hit || (*r.DB == "" || *r.DB == db) && (*r.Collection == coll || *r.Collection == "" && !strings.HasPrefix(coll, "system."))
		}
		for _, a := range p.Actions {
			if hit && !seen[a] {
				seen[a] = true
				actions = append(actions, a)
			}
		}
	}
	sort.Strings(actions)
	return actions, seen["anyAction"]
}

func dexHelpAccessMongo(ctx context.Context, h *dexErrorHelp, ad *dexMongoAdapter, in dexErrorRequest) {
	// A member always may ask this about itself; usersInfo can need a privilege.
	var out struct {
		Auth struct {
			Users []struct{ User, DB string } `bson:"authenticatedUsers"`
			Roles []struct{ Role, DB string } `bson:"authenticatedUserRoles"`
			Privs bson.RawValue               `bson:"authenticatedUserPrivileges"`
		} `bson:"authInfo"`
	}
	if ad.client.Database("admin").RunCommand(ctx, bson.D{{Key: "connectionStatus", Value: 1}, {Key: "showPrivileges", Value: true}}).Decode(&out) != nil {
		return
	}
	h.Title, h.Page = "What this account may do", "schema"
	h.Queries = []string{"db.adminCommand({ connectionStatus: 1, showPrivileges: true })"}
	if len(out.Auth.Users) == 0 {
		h.say("This connection has not signed in to any account.")
		return
	}
	var u dexMGUser
	_ = out.Auth.Privs.Unmarshal(&u.Privileges)
	var roles []string
	for _, r := range out.Auth.Roles {
		roles = append(roles, r.Role+" on "+r.DB)
	}
	who := out.Auth.Users[0]
	if len(roles) == 0 {
		h.say("The account is %s of %s. It has no role.", who.User, who.DB)
	} else {
		h.say("The account is %s of %s, with the %s %s.", who.User, who.DB, map[bool]string{true: "role", false: "roles"}[len(roles) == 1], strings.Join(roles, ", "))
	}
	db, cmd, coll := in.Database, "", ""
	if m := dexMGDeniedRe.FindStringSubmatch(in.Error.Message); m != nil {
		db, cmd, coll = m[1], m[2], m[3]
	}
	if db == "" {
		return
	}
	on, need := db, firstNonEmpty(dexMGNeeds[cmd], cmd)
	if coll != "" {
		on += "." + coll
	}
	have, all := dexMGActionsOn(u, db, coll)
	if coll == "" && db == "admin" { // a command about the server
		on = "the cluster"
		have, all = dexMGActionsOn(u, "", "")
	}
	switch {
	case all:
		h.say("On %s its roles allow every action.", on)
	case len(have) == 0:
		h.say("None of its roles allows anything on %s.", on)
	case len(have) > 12:
		h.say("On %s its roles allow %s and %d more.", on, strings.Join(have[:12], ", "), len(have)-12)
	default:
		h.say("On %s its roles allow %s.", on, strings.Join(have, ", "))
	}
	if cmd != "" && !all && !slices.Contains(have, need) {
		h.say("The command %s needs the action %s there, which is not among them.", cmd, need)
	}
}

// dexMGKeyOf is the key of a duplicate key error: the server's own copy of it, or, where only the
// message is left, the one written there.
func dexMGKeyOf(e dexError) (ns, index string, key bson.D) {
	m := dexMGDupRe.FindStringSubmatch(e.Message)
	if m != nil {
		ns, index = m[1], m[2]
	}
	if len(e.KeyValue) > 0 && bson.UnmarshalExtJSON(e.KeyValue, true, &key) == nil && len(key) > 0 {
		return ns, index, key
	}
	if m == nil {
		return ns, index, nil
	}
	stmts, err := dexShParse("db.x.find(" + m[3] + ")")
	if err != nil || len(stmts) != 1 {
		return ns, index, nil
	}
	if op, serr := dexShCommand(stmts[0], 1); serr == nil {
		key, _ = dexShGet(op.Cmd, "filter").(bson.D)
	}
	return ns, index, key
}

func dexHelpDuplicateMongo(ctx context.Context, h *dexErrorHelp, ad *dexMongoAdapter, in dexErrorRequest) {
	ns, _, key := dexMGKeyOf(in.Error)
	db, coll, ok := strings.Cut(ns, ".")
	if !ok || len(key) == 0 {
		if i := strings.Index(in.Error.Message, "dup key: "); i > 0 {
			h.say("A document with this key is already there: %s", in.Error.Message[i+len("dup key: "):])
		}
		return
	}
	text := dexDocShell(key)
	cur, err := ad.client.Database(db).Collection(coll).Find(ctx, key, options.Find().SetLimit(1).SetComment(dexOwnTag))
	if err != nil {
		h.say("A document with this key is already there: %s. It could not be read: %s", text, dexMongoError(err, ctx).Message)
		return
	}
	defer cur.Close(ctx)
	set, derr := dexMongoCursorSet(ctx, cur, 1)
	if derr != nil || len(set.Rows) == 0 {
		h.say("No committed document in %s has %s now. It was written by this same statement or transaction, by one that has not committed, or it has been deleted since.", coll, text)
		return
	}
	h.Title = "The document that is already there"
	h.Rows = &dexErrRows{Title: coll + " with " + text, Columns: set.Columns, Rows: set.Rows,
		SQL: fmt.Sprintf("db.getSiblingDB(%q).getCollection(%q).find(%s)", db, coll, text)}
}

// ---------------------------------------------------------------- Valkey

var dexVkDeniedRe = regexp.MustCompile(`(?i)User (\S+) has no permissions`)

// dexVkRules is ACL GETUSER without what is secret in it: whether the account is on, and its rules
// for commands, keys and channels, with those of its selectors after them.
type dexVkRules struct {
	On                       bool
	Commands, Keys, Channels []string
	Selectors                []string
}

func dexVkRulesOf(v dexRESPValue) (r dexVkRules) {
	pairs := func(v dexRESPValue) map[string]dexRESPValue {
		kv := map[string]dexRESPValue{}
		for i := 0; i+1 < len(v.Items); i += 2 {
			kv[v.Items[i].text()] = v.Items[i+1]
		}
		for _, p := range v.Pairs {
			kv[p.Key.text()] = p.Value
		}
		return kv
	}
	words := func(v dexRESPValue) []string {
		if v.Kind == dexRESPArray || v.Kind == dexRESPSet { // before 7.0
			return v.strs()
		}
		return strings.Fields(v.text())
	}
	kv := pairs(v)
	r.On = slices.Contains(kv["flags"].strs(), "on")
	r.Commands, r.Keys, r.Channels = words(kv["commands"]), words(kv["keys"]), words(kv["channels"])
	for _, s := range kv["selectors"].Items {
		x := pairs(s)
		r.Selectors = append(r.Selectors, strings.Join(slices.Concat(words(x["commands"]), words(x["keys"]), words(x["channels"])), " "))
	}
	return r
}

// dexVkRulesFor keeps the command rules that decide on one command: those for everything, for a
// group it is in, and for itself.
func dexVkRulesFor(rules []string, cmd string, groups []string) []string {
	var out []string
	for _, r := range rules {
		name := strings.ToLower(strings.TrimLeft(r, "+-"))
		if g, ok := strings.CutPrefix(name, "@"); ok {
			if g == "all" || slices.Contains(groups, g) {
				out = append(out, r)
			}
		} else if name == cmd || strings.HasPrefix(name, cmd+"|") || name == "allcommands" || name == "nocommands" {
			out = append(out, r)
		}
	}
	return out
}

// dexHelpAccessValkey reads the rules of the refused account with ad, a connection that may, and
// asks the server which command of the statement it refuses and why. ACL DRYRUN runs nothing. id is
// the session's own client.
func dexHelpAccessValkey(ctx context.Context, h *dexErrorHelp, ad, mine *dexValkeyAdapter, in dexErrorRequest, id string) {
	h.Title, h.Page = "What this account may do", "schema"
	if in.Error.Name == "NOAUTH" {
		h.say("This connection has not signed in, and the server asks for it. AUTH signs in.")
		return
	}
	user := ""
	if m := dexVkDeniedRe.FindStringSubmatch(in.Error.Message); m != nil {
		user = m[1]
	}
	// Before 7.2 the message does not name it, and an AUTH typed in the tab changes it: the client
	// list has it, without a question on the session's own connection.
	if user == "" && id != "" {
		if v, err := dexVKDo(ctx, ad, "CLIENT", "LIST", "ID", id); err == nil {
			for _, m := range dexValkeyClients(v.text()) {
				user = m["user"]
			}
		}
	}
	if user == "" {
		if v, err := dexVKDo(ctx, mine, "ACL", "WHOAMI"); err == nil {
			user = v.text()
		}
	}
	if user == "" {
		return
	}
	h.say("The account is %s.", user)
	v, err := dexVKDo(ctx, ad, "ACL", "GETUSER", user)
	if err != nil {
		h.say("Its rules could not be read: the account DBCanvas watches with may not run ACL GETUSER either.")
		return
	}
	h.Queries = []string{"ACL GETUSER " + dexValkeyArg(user)}
	rules := dexVkRulesOf(v)
	if !rules.On {
		h.say("It is switched off (off), so it cannot sign in again.")
	}
	// The command that is refused: the first the server says no to.
	var args []string
	why := ""
	lines, _ := dexValkeyLines(in.Statement)
	for i, l := range lines {
		a, err := dexSplitCommand(l.Text)
		if err != nil || len(a) == 0 || i >= 50 {
			break
		}
		v, err := dexVKDo(ctx, ad, append([]string{"ACL", "DRYRUN", user}, a...)...)
		if err != nil { // before 7.0, or a command the server does not know
			if len(lines) == 1 {
				args = a
			}
			break
		}
		if t := v.text(); t != "OK" {
			args, why = a, t
			break
		}
	}
	if why != "" {
		h.Queries = append(h.Queries, "ACL DRYRUN "+dexValkeyArg(user)+" "+strings.ToUpper(args[0])+" …")
		h.say("The server says of %s: %s", strings.ToUpper(args[0]), strings.TrimRight(dexMaskText(dexValkey, why), ".")+".")
	}
	show := func(what string, list []string, none string) {
		switch {
		case len(list) == 0:
			h.say("%s: %s", what, none)
		case len(list) > 20:
			h.say("%s: %s and %d more", what, strings.Join(list[:20], " "), len(list)-20)
		default:
			h.say("%s: %s", what, strings.Join(list, " "))
		}
	}
	said := strings.ToLower(why + " " + in.Error.Message)
	aboutKey, aboutChannel := strings.Contains(said, "key"), strings.Contains(said, "channel")
	switch {
	case aboutChannel:
		show("Its rules for channels", rules.Channels, "none, so it reaches no channel")
	case aboutKey:
		show("Its rules for keys", rules.Keys, "none, so it reaches no key")
	case len(args) > 0:
		cmd := strings.ToLower(args[0])
		show("Its rules that decide on "+strings.ToUpper(cmd), dexVkRulesFor(rules.Commands, cmd, dexVkGroups(ctx, ad, cmd)), "none, so it is not allowed")
	default:
		show("Its rules for commands", rules.Commands, "none, so it may run nothing")
	}
	for _, s := range rules.Selectors {
		h.say("It also has the rules (%s), which hold together: a command has to fit all of them.", s)
	}
}

// dexVkGroups are the ACL groups a command is in, from COMMAND INFO.
func dexVkGroups(ctx context.Context, ad *dexValkeyAdapter, cmd string) (out []string) {
	v, err := dexVKDo(ctx, ad, "COMMAND", "INFO", cmd)
	if err != nil || len(v.Items) != 1 || len(v.Items[0].Items) < 7 {
		return nil
	}
	for _, g := range v.Items[0].Items[6].strs() {
		out = append(out, strings.TrimPrefix(g, "@"))
	}
	return out
}

func dexKeyValueOf(d bson.D) json.RawMessage {
	raw, err := bson.Marshal(d)
	if err != nil {
		return nil
	}
	return dexKeyValueJSON(raw)
}

// dexKeyValueJSON is the keyValue of an error's raw reply, for dexError.KeyValue.
func dexKeyValueJSON(raw bson.Raw) json.RawMessage {
	d, ok := raw.Lookup("keyValue").DocumentOK()
	if !ok {
		return nil
	}
	js, err := bson.MarshalExtJSON(d, true, false)
	if err != nil {
		return nil
	}
	return js
}
