package main

// Database Explorer — Across members: settings, accounts, schema and row counts, side by side.
//
// Each comparison is one read per member that yields named values (dexFact), lined up by name
// (dexLineUp). A secret is compared by giving equal values the same letter: the page shows that
// two members hold different ones without either leaving the process.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// dexTable is a comparison as the page draws it.
type dexTable struct {
	Cluster dexCluster `json:"cluster"`
	Rows    []dexRow   `json:"rows"`
	// Same is how many rows were equal everywhere and left out.
	Same     int     `json:"same,omitempty"`
	SpreadMs float64 `json:"spreadMs"`
	Note     string  `json:"note,omitempty"`
	// Files are where each member's configuration was read, for the settings.
	Files []dexFilesRead `json:"files,omitempty"`
}

// dexCompare reads every member with fn and lines the answers up.
func (a *App) dexCompare(ctx context.Context, c dexCluster, limit time.Duration, fn func(ctx context.Context, t dexTarget, ad dexAdapter) ([]dexFact, error)) dexTable {
	fan := dexFan(ctx, a, c.Members, limit, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) ([]dexFact, error) { return fn(ctx, t, ad) })
	facts, ok := make([][]dexFact, len(fan)), make([]bool, len(fan))
	for i, f := range fan {
		if ok[i] = f.Err == nil; ok[i] {
			facts[i] = f.Val
		}
		c.Members[i].Error = f.Err
	}
	return dexTable{Cluster: c, Rows: dexLineUp(facts, ok), SpreadMs: dexSpread(fan)}
}

func (t *dexTable) onlyDiffering() {
	kept := []dexRow{}
	for _, r := range t.Rows {
		if r.Differs {
			kept = append(kept, r)
		}
	}
	t.Same = len(t.Rows) - len(kept)
	t.Rows = kept
}

// dexLetters replaces the values of a row with a letter each, equal values the same one.
func dexLetters(r *dexRow, word string) {
	seen := map[string]string{}
	for i, c := range r.Cells {
		if c == nil || *c == "" {
			continue
		}
		if seen[*c] == "" {
			seen[*c] = word
			if r.Differs {
				seen[*c] += " (" + string(rune('A'+min(len(seen)-1, 25))) + ")"
			}
		}
		v := seen[*c]
		r.Cells[i] = &v
	}
}

// ---------------------------------------------------------------- settings

var (
	// Settings that hold a secret, or a string with one in it.
	dexReSecretName = regexp.MustCompile(`(?i)(password|passwd|requirepass|masterauth|primaryauth|sst_auth|passphrase|key-file-pass|secret|querypassword|bindpw)`)
	dexNotSecret    = regexp.MustCompile(`(?i)^(validate_password|password_history|password_reuse|password_require|default_password_lifetime|disconnect_on_expired_password|password_encryption|old_passwords|strict_password_validation|simple_password_check|cracklib|.*_password_lifetime|sha256_password_|caching_sha2_password_|generate_password|mysql_native_password|.*public_key_path|.*private_key_path|scram_iterations)`)
	dexReSecretIn   = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret)\s*=\s*('(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"|[^\s;,'"]+)`)
	dexReURLPass    = regexp.MustCompile(`(://[^\s:/@]*:)[^\s@]+@`)
)

func dexSecretSetting(name string) bool {
	return dexReSecretName.MatchString(name) && !dexNotSecret.MatchString(name)
}

// dexHideIn hides a password inside a value, such as primary_conninfo.
func dexHideIn(v string) string {
	return dexReURLPass.ReplaceAllString(dexReSecretIn.ReplaceAllString(v, "$1=(hidden)"), "${1}(hidden)@")
}

// dexExpectedSettings are the settings that name a server or its files, so they are meant to
// differ between members.
var dexExpectedSettings = map[string]map[string]string{
	dexMySQL: dexWhy(
		"identifies the server", "server_id", "server_uuid", "server_uid", "hostname", "wsrep_node_name", "wsrep_node_address", "wsrep_node_incoming_address",
		"wsrep_sst_receive_address", "report_host", "report_port", "bind_address", "admin_address", "port", "mysqlx_port", "socket", "mysqlx_socket",
		"group_replication_local_address", "group_replication_group_seeds", "wsrep_cluster_address", "server_id_bits", "admin_port",
		"|names a file on the server", "general_log_file", "slow_query_log_file", "log_error", "log_slow_query_file", "pid_file", "log_bin_basename", "log_bin_index",
		"relay_log", "relay_log_basename", "relay_log_index", "relay_log_info_file", "datadir", "tmpdir", "ssl_cert", "ssl_key", "mysqlx_ssl_cert", "mysqlx_ssl_key", "admin_ssl_cert", "admin_ssl_key",
		"slave_load_tmpdir", "replica_load_tmpdir", "innodb_data_home_dir", "innodb_log_group_home_dir", "innodb_tmpdir", "innodb_undo_directory", "secure_file_priv",
		"|moves with every transaction", "gtid_executed", "gtid_purged", "gtid_binlog_pos", "gtid_binlog_state", "gtid_current_pos", "gtid_slave_pos", "timestamp", "pseudo_thread_id",
		"wsrep_start_position", "wsrep_gtid_domain_id",
		"|a replica refuses writes and the writer does not", "read_only", "super_read_only", "event_scheduler",
		"|Galera gives each member its own", "auto_increment_offset"),
	dexPostgres: dexWhy(
		"identifies the server", "cluster_name", "listen_addresses", "port", "primary_conninfo", "primary_slot_name", "unix_socket_directories",
		"|names a file on the server", "data_directory", "config_file", "hba_file", "ident_file", "external_pid_file", "ssl_cert_file", "ssl_key_file", "log_directory", "log_filename",
		"|a replica and a primary differ in it", "in_hot_standby", "transaction_read_only", "synchronous_standby_names"),
	dexValkey: dexWhy(
		"identifies the server", "bind", "port", "tls-port", "cluster-announce-ip", "cluster-announce-hostname", "cluster-announce-port", "cluster-announce-tls-port", "cluster-announce-bus-port",
		"cluster-announce-human-nodename", "cluster-announce-client-ipv4", "replica-announce-ip", "slave-announce-ip", "replica-announce-port", "slave-announce-port", "bind-source-addr",
		"|a replica names its primary", "replicaof", "slaveof",
		"|names a file on the server", "dir", "logfile", "pidfile", "dbfilename", "aclfile", "cluster-config-file", "unixsocket", "tls-cert-file", "tls-key-file"),
	dexMongoDB: dexWhy(
		"identifies the server", "net.bindIp", "net.port",
		"|names a file on the server", "storage.dbPath", "systemLog.path", "processManagement.pidFilePath", "net.tls.certificateKeyFile", "net.tls.clusterFile", "config",
		"|each shard has its own", "replication.replSetName", "sharding.clusterRole", "sharding.configDB"),
}

// dexWhy builds a name → reason map: a word that starts with "|" is the reason for what follows.
func dexWhy(first string, names ...string) map[string]string {
	out, why := map[string]string{}, first
	for _, n := range names {
		if strings.HasPrefix(n, "|") {
			why = n[1:]
			continue
		}
		out[n] = why
	}
	return out
}

// dexExplainRow says why a setting that differs was meant to. Beyond the list above, a value that
// is the same but for the member's own name in it is one too.
func dexExplainRow(engine string, r *dexRow, ms []dexMember) {
	if !r.Differs {
		return
	}
	name := strings.TrimPrefix(r.Name, "wsrep_provider_options: ")
	if why := dexExpectedSettings[engine][name]; why != "" {
		r.Expected = why
		return
	}
	if name != r.Name && (name == "base_host" || name == "gmcast.listen_addr" || name == "ist.recv_addr" || name == "gmcast.group") {
		r.Expected = "identifies the server"
		return
	}
	own := make([]*string, len(r.Cells))
	ok := make([]bool, len(r.Cells))
	for i, c := range r.Cells {
		if c == nil {
			continue
		}
		v := *c
		short, _, _ := strings.Cut(ms[i].Host, ".")
		for _, h := range []string{ms[i].Host, short} {
			if h != "" {
				v = strings.ReplaceAll(v, h, "{host}")
			}
		}
		own[i], ok[i] = &v, ms[i].Error == nil
	}
	for i := range r.Cells {
		if r.Cells[i] == nil && ms[i].Error == nil {
			return
		}
	}
	if !dexCellsDiffer(own, ok) {
		r.Expected = "holds the server's own name"
	}
}

// dexReadSettings reads a server's settings. dynamic are those the server says were set while it ran
// (false: it may have been), nil where it does not say; notes are the server's other remarks.
func dexReadSettings(ctx context.Context, ad dexAdapter, engine string) (facts []dexFact, dynamic map[string]bool, notes map[string]string, err error) {
	notes = map[string]string{}
	switch engine {
	case dexMySQL:
		_, rows, err := dexReadText(ctx, ad, "", "SHOW GLOBAL VARIABLES")
		if err != nil {
			return nil, nil, nil, err
		}
		for _, r := range rows {
			n, v := dexText(r[0]), dexText(r[1])
			if n == "wsrep_provider_options" {
				for _, o := range strings.Split(v, ";") {
					if k, x, ok := strings.Cut(o, "="); ok {
						facts = append(facts, dexFact{Name: n + ": " + strings.TrimSpace(k), Val: strings.TrimSpace(x)})
					}
				}
				continue
			}
			facts = append(facts, dexFact{Name: n, Val: v})
		}
		// Where a value came from: MySQL 8.0 and later, and MariaDB, in tables of their own.
		for _, q := range []string{"SELECT VARIABLE_NAME FROM performance_schema.variables_info WHERE VARIABLE_SOURCE = 'DYNAMIC'",
			"SELECT LOWER(VARIABLE_NAME) FROM information_schema.SYSTEM_VARIABLES WHERE GLOBAL_VALUE_ORIGIN = 'SQL'"} {
			if _, rows, err := dexReadText(ctx, ad, "", q); err == nil {
				dynamic = map[string]bool{}
				for _, r := range rows {
					dynamic[dexText(r[0])] = true
				}
				// MySQL marks a setting this way for a SET in anybody's session too, so for one that a session
				// has of its own the mark says nothing.
				if _, own, err := dexReadText(ctx, ad, "", "SELECT v.VARIABLE_NAME FROM performance_schema.variables_by_thread v JOIN performance_schema.threads t ON t.THREAD_ID = v.THREAD_ID WHERE t.PROCESSLIST_ID = CONNECTION_ID()"); err == nil {
					for _, r := range own {
						if dynamic[dexText(r[0])] && len(own) < dexMaxLimit {
							dynamic[dexText(r[0])] = false
						}
					}
				}
				break
			}
		}
	case dexPostgres:
		_, rows, err := dexReadText(ctx, ad, "", "SELECT name, setting || coalesce(' ' || nullif(unit, ''), ''), pending_restart::text, source FROM pg_settings WHERE source NOT IN ('client', 'session') ORDER BY name")
		if err != nil {
			return nil, nil, nil, err
		}
		for _, r := range rows {
			facts = append(facts, dexFact{Name: dexText(r[0]), Val: dexText(r[1])})
			if p := dexText(r[2]); p == "true" || p == "t" {
				notes[dexText(r[0])] = "changed in the configuration, and waiting for a restart"
			}
		}
	case dexValkey:
		_, rows, err := dexReadText(ctx, ad, "0", "CONFIG GET *")
		if err != nil {
			return nil, nil, nil, err
		}
		for _, r := range rows {
			if len(r) == 2 {
				facts = append(facts, dexFact{Name: dexText(r[0]), Val: dexText(r[1])})
			}
		}
	case dexMongoDB:
		opts, err := dexAskMongo(ctx, ad, "admin", `{"getCmdLineOpts":1}`)
		if err != nil {
			return nil, nil, nil, err
		}
		dexFlatten("", dexPath(opts, "parsed"), func(k, v string) { facts = append(facts, dexFact{Group: "Started with", Name: k, Val: v}) })
		params, err := dexAskMongo(ctx, ad, "admin", `{"getParameter":"*"}`)
		if err != nil {
			return nil, nil, nil, err
		}
		for k, v := range params {
			if k != "ok" && !strings.HasPrefix(k, "$") && k != "operationTime" && k != "lastCommittedOpTime" {
				b, _ := json.Marshal(v)
				facts = append(facts, dexFact{Group: "Parameters", Name: k, Val: strings.Trim(string(b), `"`)})
			}
		}
		if p, err := dexAskMongo(ctx, ad, "admin", `{"profile":-1}`); err == nil {
			facts = append(facts, dexFact{Group: "Parameters", Name: "profiler slowms", Val: dexExt(p["slowms"])})
		}
	default:
		return nil, nil, nil, fmt.Errorf("%s has no settings to read here", engine)
	}
	sort.SliceStable(facts, func(i, j int) bool {
		if facts[i].Group != facts[j].Group {
			return facts[i].Group > facts[j].Group
		}
		return facts[i].Name < facts[j].Name
	})
	return facts, dynamic, notes, nil
}

func dexFlatten(prefix string, v any, add func(k, v string)) {
	if m, ok := v.(map[string]any); ok && len(m) > 0 {
		for k, x := range m {
			dexFlatten(strings.TrimPrefix(prefix+"."+k, "."), x, add)
		}
		return
	}
	if s, ok := v.(string); ok {
		add(prefix, s)
		return
	}
	b, _ := json.Marshal(v)
	add(prefix, string(b))
}

func (a *App) dexCompareSettings(ctx context.Context, c dexCluster) dexTable {
	notes, conf := make([]map[string]string, len(c.Members)), make([]map[string]dexConfVal, len(c.Members))
	files := make([]dexFilesRead, len(c.Members))
	at := map[string]int{}
	for i, m := range c.Members {
		at[m.ID] = i
	}
	t := a.dexCompare(ctx, c, 20*time.Second, func(ctx context.Context, t dexTarget, ad dexAdapter) ([]dexFact, error) {
		i := at[t.Conn.ID]
		fs, dynamic, n, err := dexReadSettings(ctx, ad, t.Conn.Engine)
		if err == nil {
			files[i], conf[i] = a.dexFileNotes(ctx, t, ad, fs, dynamic, n)
		}
		notes[i] = n
		return fs, err
	})
	for i := range t.Rows {
		r := &t.Rows[i]
		dexExplainRow(c.Engine, r, t.Cluster.Members)
		r.Reading = dexSettingReading(c, *r)
		if dexSecretSetting(r.Name) {
			dexLetters(r, "set")
		}
		for j, cell := range r.Cells {
			if cell != nil {
				v := dexHideIn(*cell)
				r.Cells[j] = &v
			}
			if n := notes[j][r.Name]; n != "" {
				if r.Notes == nil {
					r.Notes = map[int]string{}
				}
				r.Notes[j] = n
			}
		}
		if r.Reading == "" {
			r.Reading = dexNotInFiles(*r, conf)
		}
	}
	sort.SliceStable(t.Rows, func(i, j int) bool {
		if t.Rows[i].Group != t.Rows[j].Group {
			return t.Rows[i].Group > t.Rows[j].Group
		}
		return t.Rows[i].Name < t.Rows[j].Name
	})
	t.Files = files
	return t
}

func (a *App) handleDexMembersSettings(w http.ResponseWriter, r *http.Request) {
	a.dexMembersTable(w, r, 60, func(ctx context.Context, c dexCluster) (dexTable, error) {
		return a.dexCompareSettings(ctx, c), nil
	})
}

// dexMembersTable is the shared shape of the comparison handlers.
func (a *App) dexMembersTable(w http.ResponseWriter, r *http.Request, secs int, fn func(ctx context.Context, c dexCluster) (dexTable, error)) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(secs)*time.Second)
	defer cancel()
	c, ok := a.dexMembersOf(w, r, ctx)
	if !ok {
		return
	}
	if len(c.Members) == 0 {
		writeJSON(w, http.StatusOK, dexTable{Cluster: c, Rows: []dexRow{}})
		return
	}
	t, err := fn(ctx, c)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"cluster": c, "error": dexAsDexError(c.Engine, err)})
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// ---------------------------------------------------------------- accounts

var dexUserMax = 300 // accounts whose grants are read per member: MySQL takes a statement for each

const (
	dexPwRow   = "password"
	dexGranted = "granted"
	dexUserNot = "not read"
)

// dexUsersRead is one member's accounts, with what was not read of them.
type dexUsersRead struct {
	facts    []dexFact
	notes    []string        // for a sentence that starts with the member's name
	noGrants map[string]bool // accounts whose grants were not read
	noPw     bool
}

var dexReAuthPart = regexp.MustCompile(`(?i)\s+IDENTIFIED\s+(BY|VIA|WITH)\s+.*?(\s+(WITH|REQUIRE)\s+|$)`)

func dexReadUsers(ctx context.Context, ad dexAdapter, engine string) (out dexUsersRead, err error) {
	add := func(who, what, val string) { out.facts = append(out.facts, dexFact{Name: who, Sub: what, Val: val}) }
	noPasswords := func(err error) {
		out.noPw = true
		out.notes = append(out.notes, "the account may not read passwords, so they are not compared: "+err.Error())
	}
	switch engine {
	case dexMySQL:
		// mysql.user is a view in MariaDB 10.4 and later, with these columns.
		cols, rows, err := dexReadText(ctx, ad, "", "SELECT * FROM mysql.user ORDER BY User, Host")
		if err != nil {
			return out, err
		}
		out.noGrants = map[string]bool{}
		refused, why := 0, error(nil)
		if len(rows) > dexUserMax {
			out.notes = append(out.notes, fmt.Sprintf("there are %d accounts, and the grants of the first %d were read. Those of the others are not compared.", len(rows), dexUserMax))
		}
		for n, r := range rows {
			m := map[string]string{}
			for i, c := range cols {
				m[strings.ToLower(c)] = dexText(r[i])
			}
			who := m["user"] + "@" + m["host"]
			if m["is_role"] == "Y" {
				add(who, "signs in with", "nothing: it is a role")
			} else {
				add(who, "signs in with", m["plugin"])
				add(who, dexPwRow, dexFirst(m, "authentication_string", "password"))
			}
			if m["account_locked"] == "Y" {
				add(who, "locked", "yes")
			}
			if m["password_expired"] == "Y" {
				add(who, "password expired", "yes")
			}
			if n >= dexUserMax {
				out.noGrants[who] = true
				continue
			}
			name := dexQuoteLiteral(dexMySQL, m["user"]) + "@" + dexQuoteLiteral(dexMySQL, m["host"])
			if m["is_role"] == "Y" {
				name = dexQuoteLiteral(dexMySQL, m["user"])
			}
			_, gs, err := dexReadText(ctx, ad, "", "SHOW GRANTS FOR "+name)
			if err != nil {
				out.noGrants[who] = true
				if refused++; why == nil {
					why = err
				}
				continue
			}
			for _, g := range gs {
				text := dexReAuthPart.ReplaceAllString(dexText(g[0]), "$2")
				if i := strings.LastIndex(text, " TO "); i > 0 {
					rest := text[i:]
					if text = text[:i]; strings.HasSuffix(rest, "WITH GRANT OPTION") {
						text += " WITH GRANT OPTION"
					}
				}
				add(who, text, dexGranted)
			}
		}
		if refused > 0 {
			out.notes = append(out.notes, fmt.Sprintf("the grants of %d accounts could not be read, and are not compared: %s", refused, why))
		}
	case dexPostgres:
		_, rows, err := dexReadText(ctx, ad, "", `SELECT r.rolname, coalesce(nullif(concat_ws(', ', CASE WHEN rolsuper THEN 'superuser' END, CASE WHEN rolcanlogin THEN 'login' END,
		    CASE WHEN rolcreatedb THEN 'create databases' END, CASE WHEN rolcreaterole THEN 'create roles' END, CASE WHEN rolreplication THEN 'replication' END,
		    CASE WHEN rolbypassrls THEN 'bypass row security' END), ''), 'none'),
		  rolconnlimit::text, rolvaliduntil::text, coalesce(array_to_string(rolconfig, ', '), ''),
		  (SELECT string_agg(g.rolname, ', ' ORDER BY g.rolname) FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid WHERE m.member = r.oid)
		  FROM pg_roles r WHERE r.rolname !~ '^pg_' ORDER BY 1`)
		if err != nil {
			return out, err
		}
		for _, r := range rows {
			who := dexText(r[0])
			add(who, "may", dexText(r[1]))
			if v := dexText(r[2]); v != "-1" {
				add(who, "connection limit", v)
			}
			for i, what := range []string{"password valid until", "settings", "member of"} {
				if v := dexText(r[3+i]); v != "" {
					add(who, what, dexHideIn(v))
				}
			}
		}
		if _, rows, err := dexReadText(ctx, ad, "", "SELECT rolname, rolpassword FROM pg_authid WHERE rolpassword IS NOT NULL"); err == nil {
			for _, r := range rows {
				add(dexText(r[0]), dexPwRow, dexText(r[1]))
			}
		} else {
			noPasswords(err)
		}
		if _, rows, err := dexReadText(ctx, ad, "", "SELECT datname, array_to_string(datacl, ', ') FROM pg_database WHERE datacl IS NOT NULL ORDER BY 1"); err == nil {
			for _, r := range rows {
				add("database "+dexText(r[0]), "privileges", dexText(r[1]))
			}
		}
	case dexValkey:
		_, rows, err := dexReadText(ctx, ad, "0", "ACL LIST")
		if err != nil {
			return out, err
		}
		for _, r := range rows {
			who, rules, pw := dexACL(dexText(r[len(r)-1]))
			add(who, "rules", rules)
			if pw != "" {
				add(who, dexPwRow, pw)
			}
		}
	case dexMongoDB:
		m, err := dexAskMongo(ctx, ad, "admin", `{"usersInfo":{"forAllDBs":true},"showCredentials":true}`)
		if err != nil {
			first := err
			if m, err = dexAskMongo(ctx, ad, "admin", `{"usersInfo":{"forAllDBs":true}}`); err != nil {
				return out, err
			}
			noPasswords(first)
		}
		us, _ := m["users"].([]any)
		for _, u := range us {
			who := dexStr(dexPath(u, "user")) + "@" + dexStr(dexPath(u, "db"))
			if c, _ := dexPath(u, "credentials").(map[string]any); len(c) > 0 {
				var how []string
				for k := range c {
					how = append(how, k)
				}
				sort.Strings(how)
				add(who, "signs in with", strings.Join(how, ", "))
				// A digest even here: what the server keeps is enough to sign in with.
				b, _ := json.Marshal(c)
				add(who, dexPwRow, fmt.Sprintf("%x", sha256.Sum256(b)))
			}
			roles, _ := dexPath(u, "roles").([]any)
			for _, r := range roles {
				add(who, "role "+dexStr(dexPath(r, "role"))+" on "+dexStr(dexPath(r, "db")), dexGranted)
			}
		}
	default:
		return out, fmt.Errorf("%s has no accounts to read here", engine)
	}
	return out, nil
}

// dexACL reads a line of ACL LIST, taking the password hashes out of its rules.
func dexACL(line string) (who, rules, pw string) {
	f := strings.Fields(line)
	if len(f) < 2 {
		return line, "", ""
	}
	var keep, pws []string
	for _, x := range f[2:] {
		if strings.HasPrefix(x, "#") {
			pws = append(pws, x)
		} else {
			keep = append(keep, x)
		}
	}
	sort.Strings(pws)
	return f[1], strings.Join(keep, " "), strings.Join(pws, "")
}

// dexUserRows hides the passwords, and takes out of a row the members whose part of it was not read:
// a grant that nobody asked for is not missing.
func dexUserRows(rows []dexRow, reads []dexUsersRead, ok []bool) {
	for j := range rows {
		r := &rows[j]
		read := slices.Clone(ok)
		grant := slices.ContainsFunc(r.Cells, func(c *string) bool { return dexText(c) == dexGranted })
		for i := range reads {
			if ok[i] && r.Cells[i] == nil && (r.Sub == dexPwRow && reads[i].noPw || grant && reads[i].noGrants[r.Name]) {
				read[i] = false
			}
		}
		if slices.Equal(read, ok) {
			if r.Sub == dexPwRow {
				dexLetters(r, "set")
			}
			continue
		}
		if r.Differs, r.Odd = dexCellsDiffer(r.Cells, read), nil; r.Differs {
			r.Odd = dexOdd(r.Cells, read)
		}
		if r.Sub == dexPwRow {
			dexLetters(r, "set")
		}
		for i := range read {
			if ok[i] && !read[i] {
				not := dexUserNot
				r.Cells[i] = &not
			}
		}
	}
}

func (a *App) handleDexMembersUsers(w http.ResponseWriter, r *http.Request) {
	a.dexMembersTable(w, r, 90, func(ctx context.Context, c dexCluster) (dexTable, error) {
		reads, at := make([]dexUsersRead, len(c.Members)), map[string]int{}
		for i, m := range c.Members {
			at[m.ID] = i
		}
		t := a.dexCompare(ctx, c, 60*time.Second, func(ctx context.Context, t dexTarget, ad dexAdapter) ([]dexFact, error) {
			r, err := dexReadUsers(ctx, ad, t.Conn.Engine)
			reads[at[t.Conn.ID]] = r
			return r.facts, err
		})
		ok := make([]bool, len(reads))
		for i := range ok {
			ok[i] = t.Cluster.Members[i].Error == nil
		}
		dexUserRows(t.Rows, reads, ok)
		sort.SliceStable(t.Rows, func(i, j int) bool { return t.Rows[i].Name < t.Rows[j].Name })
		t.Note = "Passwords are compared, not shown."
		if c.Engine != dexValkey { // its hashes have no salt
			t.Note += " An account made separately on two members can hold the same password and still differ here, because each is stored with a salt of its own."
		}
		switch c.Engine {
		case dexPostgres:
			t.Note += " Privileges on tables, schemas and functions are compared under Schema."
		case dexMongoDB:
			t.Note += " What a role of your own allows is not compared."
		}
		for i, r := range reads {
			for _, n := range r.notes {
				if ok[i] {
					t.Note += " On " + c.Members[i].Label + ", " + strings.TrimSuffix(n, ".") + "."
				}
			}
		}
		if c.Kind == "patroni" || c.Kind == "repmgr" || c.Kind == "pgstream" {
			t.Note = "Streaming replication copies accounts with everything else, so a difference here means a replica is behind. " + t.Note
		}
		return t, nil
	})
}

func dexJSONText(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// dataMembers leaves out the members that hold no data of their own.
func (c *dexCluster) dataMembers() {
	out := []dexMember{}
	for _, m := range c.Members {
		if !m.Router && !m.Config {
			out = append(out, m)
		}
	}
	c.Members = out
	if c.Sharded && c.oneSet() {
		c.Sharded = false // copies of one shard
	}
}

// oneSet says the members are all of one shard's replica set, and so hold the same rows.
func (c *dexCluster) oneSet() bool {
	for _, m := range c.Members {
		if m.Set == "" || m.Set != c.Members[0].Set {
			return false
		}
	}
	return len(c.Members) > 0
}

// dexTableParam is the table a request names, with its schema where one is given.
func dexTableParam(r *http.Request) string {
	n, s := r.URL.Query().Get("name"), r.URL.Query().Get("schema")
	if n != "" && s != "" {
		return s + "." + n
	}
	return n
}

// ---------------------------------------------------------------- row counts

func dexReadCounts(ctx context.Context, ad dexAdapter, engine, db string, only map[string]bool, exact bool) ([]dexFact, error) {
	var out []dexFact
	if engine == dexMongoDB {
		page, err := ad.ListObjects(ctx, db, "", "Collections", "", "")
		if err != nil {
			return nil, err
		}
		for _, n := range page.Nodes {
			if only != nil && !only[n.Name] {
				continue
			}
			v := ""
			if n.Rows != nil {
				v = fmt.Sprint(*n.Rows)
			}
			if exact {
				req := dexQueryRequest{Database: db}
				req.Mongo.Operation, req.Mongo.Collection = "count", n.Name
				res, err := ad.Query(ctx, req)
				if err != nil {
					return nil, err
				}
				if res.Error != nil {
					return nil, res.Error
				}
				if len(res.Sets) == 1 && len(res.Sets[0].Rows) == 1 {
					v = dexStr(res.Sets[0].Rows[0][0])
				}
			}
			out = append(out, dexFact{Name: n.Name, Val: v})
		}
		return out, nil
	}
	q := "SELECT TABLE_NAME, COALESCE(TABLE_ROWS, 0) FROM information_schema.TABLES WHERE TABLE_TYPE = 'BASE TABLE' AND TABLE_SCHEMA = " + dexQuoteLiteral(dexMySQL, db) + " ORDER BY 1"
	from := func(n string) string { return dexQuoteIdent(dexMySQL, db) + "." + dexQuoteIdent(dexMySQL, n) }
	switch engine {
	case dexPostgres:
		q = "SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname), CASE WHEN c.reltuples < 0 THEN 'not analyzed' ELSE c.reltuples::bigint::text END FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','m') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast|temp)' ORDER BY 1"
		from = func(n string) string { return n }
	case dexMySQL:
	default:
		return nil, fmt.Errorf("Valkey has no tables to count. The number of keys is in Cluster state")
	}
	_, rows, err := dexReadText(ctx, ad, db, q)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		n, v := dexText(r[0]), dexText(r[1])
		if only != nil && !only[n] && !only[strings.ReplaceAll(n, `"`, "")] {
			continue
		}
		if exact {
			_, c, err := dexReadText(ctx, ad, db, "SELECT COUNT(*) FROM "+from(n))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", n, err)
			}
			if len(c) == 1 {
				v = dexText(c[0][0])
			}
		}
		out = append(out, dexFact{Name: n, Val: v})
	}
	return out, nil
}

// dexCountsAtOne counts in snapshots that all have the same position. ok is false when there are none
// to be had, or a member could not finish in its own.
func (a *App) dexCountsAtOne(ctx context.Context, c dexCluster, db string, only map[string]bool) (t dexTable, ok bool) {
	c.Members = slices.Clone(c.Members)
	run, done := a.dexSumHold(ctx, &c, db, a.dexLead(ctx, c))
	defer done()
	if _, n := run.taking(); n < len(c.Members) || !run.fix(ctx) {
		return t, false
	}
	facts, oks := make([][]dexFact, len(c.Members)), make([]bool, len(c.Members))
	var wg sync.WaitGroup
	t0 := time.Now()
	for i, s := range run.held {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			facts[i], err = dexReadCounts(ctx, s.ad, c.Engine, db, only, true)
			oks[i] = err == nil
		}()
	}
	wg.Wait()
	if slices.Contains(oks, false) {
		return t, false
	}
	return dexTable{Cluster: c, Rows: dexLineUp(facts, oks), SpreadMs: float64(time.Since(t0).Milliseconds()), Note: "Counted. " + run.words(dexQuiet{})}, true
}

// dexLead is the member that takes writes, or the first.
func (a *App) dexLead(ctx context.Context, c dexCluster) int {
	for i, f := range dexFan(ctx, a, c.Members, dexFanReadTime, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) (bool, error) {
		st, err := dexReadState(ctx, ad, t.Conn.Engine)
		return st.Writer && st.Role != "replica", err
	}) {
		if f.Val {
			return i
		}
	}
	return 0
}

func (a *App) dexCompareCounts(ctx context.Context, c dexCluster, db string, only map[string]bool, exact bool) dexTable {
	c.dataMembers()
	read := func(only map[string]bool) dexTable {
		return a.dexCompare(ctx, c, 4*time.Minute, func(ctx context.Context, t dexTarget, ad dexAdapter) ([]dexFact, error) {
			return dexReadCounts(ctx, ad, t.Conn.Engine, db, only, exact)
		})
	}
	if exact && !c.Sharded && len(c.Members) > 1 && (c.Engine == dexMySQL || c.Engine == dexPostgres) {
		if t, ok := a.dexCountsAtOne(ctx, c, db, only); ok {
			return t
		}
	}
	before := a.dexPositions(ctx, c, exact && !c.Sharded)
	t := read(only)
	if !exact {
		t.Note = "These are the servers' own estimates. They differ between members even when the rows are the same, so a difference here says nothing on its own."
		return t
	}
	if c.Sharded {
		t.Note = "Each shard holds its own part of the rows, so the counts are meant to differ."
		for i := range t.Rows {
			t.Rows[i].Expected = "each shard has its own rows"
		}
		return t
	}
	// A count that differs is read again: a write that one member had and another had not yet is
	// not a difference in the data.
	again := map[string]bool{}
	for _, r := range t.Rows {
		if r.Differs {
			again[r.Name] = true
		}
	}
	if len(again) > 0 && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
		second := map[string]dexRow{}
		t2 := read(again)
		for _, r := range t2.Rows {
			second[r.Name] = r
		}
		for i := range t.Rows {
			if r, ok := second[t.Rows[i].Name]; ok {
				t.Rows[i] = r
			}
		}
		for i := range t2.Cluster.Members {
			if e := t2.Cluster.Members[i].Error; e != nil {
				t.Cluster.Members[i].Error = e
			}
		}
	}
	quiet := dexSamePosition(before, a.dexPositions(ctx, c, true))
	t.Note = "Counted. " + quiet.words()
	if len(again) > 0 {
		t.Note += " What differed at first was counted a second time."
	}
	return t
}

func (a *App) handleDexMembersCounts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	db, exact := q.Get("database"), q.Get("exact") == "1"
	var only map[string]bool
	if n := dexTableParam(r); n != "" {
		only = map[string]bool{n: true}
	}
	a.dexMembersTable(w, r, 300, func(ctx context.Context, c dexCluster) (dexTable, error) {
		if db == "" {
			return dexTable{}, fmt.Errorf("pick a database first")
		}
		return a.dexCompareCounts(ctx, c, db, only, exact), nil
	})
}

// ---------------------------------------------------------------- keys of a Valkey cluster

type dexShardKey struct {
	Key    string `json:"key"`
	Type   string `json:"type"`
	TTL    string `json:"ttl,omitempty"`
	Member string `json:"member"`
}

// GET /api/dbexplorer/connections/{cid}/members/keys?match=&type=
func (a *App) handleDexMembersKeys(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	c, ok := a.dexMembersOf(w, r, ctx)
	if !ok {
		return
	}
	if c.Engine != dexValkey {
		writeErr(w, http.StatusBadRequest, "only a Valkey cluster has keys to list this way")
		return
	}
	type page struct {
		keys []dexShardKey
		more bool
		skip bool
	}
	q := r.URL.Query()
	fan := dexFan(ctx, a, c.Members, 30*time.Second, func(ctx context.Context, i int, _ dexTarget, ad dexAdapter) (page, error) {
		// A replica holds a copy of its primary's keys, which would be listed twice.
		rep, err := dexInfo(ctx, ad, "replication")
		if err != nil {
			return page{}, err
		}
		if rep["role"] != "master" {
			return page{skip: true}, nil
		}
		p, err := ad.ListObjects(ctx, "0", "", q.Get("type"), "", q.Get("match"))
		if err != nil {
			return page{}, err
		}
		out := page{more: p.More}
		for _, n := range p.Nodes {
			out.keys = append(out.keys, dexShardKey{Key: n.Name, Type: n.Badge, TTL: strings.TrimPrefix(n.Detail, "TTL "), Member: c.Members[i].Label})
		}
		return out, nil
	})
	keys, more, read := []dexShardKey{}, []string{}, 0
	for i, f := range fan {
		c.Members[i].Error = f.Err
		if f.Err != nil || f.Val.skip {
			continue
		}
		read++
		keys = append(keys, f.Val.keys...)
		if f.Val.more {
			more = append(more, c.Members[i].Label)
		}
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].Key < keys[j].Key })
	writeJSON(w, http.StatusOK, map[string]any{"cluster": c, "keys": keys, "more": more, "read": read})
}
