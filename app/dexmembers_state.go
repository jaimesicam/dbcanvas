package main

// Database Explorer — Across members: what each server says about its place in the cluster.
//
// One read per member gives its role, how far behind it is, and the values worth lining up. The
// readings under them are small rules that name the values they compared; the values are always
// shown, so a rule that is wrong is seen to be.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// dexFact is one named value of one member. Sub qualifies the name (a table's column, an
// account's privilege).
type dexFact struct {
	Group, Name, Sub, Val string
}

// dexRow is one name with a value per member, in the order of the members; nil where a member has
// none.
type dexRow struct {
	Group   string    `json:"group,omitempty"`
	Name    string    `json:"name"`
	Sub     string    `json:"sub,omitempty"`
	Cells   []*string `json:"cells"`
	Differs bool      `json:"differs"`
	// Odd are the positions whose value is not the one most members have; every position when no
	// value has a majority. Decided here, before a secret in the cells is hidden.
	Odd []int `json:"odd,omitempty"`
	// Expected says why this value is meant to differ between members, "" when it is not.
	Expected string `json:"expected,omitempty"`
	// Notes are remarks on one member's cell, by the member's position.
	Notes map[int]string `json:"notes,omitempty"`
}

// dexReading is a remark on a row of the state table: what one value means, and for which member.
type dexReading struct {
	Member int    `json:"member"` // position, -1 for the cluster as a whole
	Row    string `json:"row"`
	Text   string `json:"text"`
	Tone   string `json:"tone"` // warning | danger | info
}

// dexLineUp makes rows of the members' facts. Names keep the order the members give them in. A
// member that could not be read takes no part in the comparison.
func dexLineUp(facts [][]dexFact, ok []bool) []dexRow {
	type key struct{ g, n, s string }
	at := map[key]int{}
	rows := []dexRow{}
	for i, fs := range facts {
		for _, f := range fs {
			k := key{f.Group, f.Name, f.Sub}
			j, seen := at[k]
			if !seen {
				j = len(rows)
				at[k] = j
				rows = append(rows, dexRow{Group: f.Group, Name: f.Name, Sub: f.Sub, Cells: make([]*string, len(facts))})
			}
			v := f.Val
			rows[j].Cells[i] = &v
		}
	}
	for j := range rows {
		if rows[j].Differs = dexCellsDiffer(rows[j].Cells, ok); rows[j].Differs {
			rows[j].Odd = dexOdd(rows[j].Cells, ok)
		}
	}
	return rows
}

func dexCellsDiffer(cells []*string, ok []bool) bool {
	var first *string
	seen := false
	for i, c := range cells {
		if !ok[i] {
			continue
		}
		if !seen {
			first, seen = c, true
			continue
		}
		if (c == nil) != (first == nil) || c != nil && *c != *first {
			return true
		}
	}
	return false
}

func dexOdd(cells []*string, ok []bool) []int {
	key := func(c *string) string {
		if c == nil {
			return "-"
		}
		return "=" + *c
	}
	n, read := map[string]int{}, 0
	for i, c := range cells {
		if ok[i] {
			n[key(c)]++
			read++
		}
	}
	out := []int{}
	for i, c := range cells {
		if ok[i] && n[key(c)]*2 <= read {
			out = append(out, i)
		}
	}
	return out
}

// dexMemberState is one member's read.
type dexMemberState struct {
	Role   string
	Writer bool
	Lag    string
	Behind bool
	Facts  []dexFact
	v      map[string]string // the facts by name, and a few raw values the rules need
}

func (s *dexMemberState) add(group, name, val string) {
	if val == "" {
		return
	}
	s.v[name] = val
	s.Facts = append(s.Facts, dexFact{Group: group, Name: name, Val: val})
}

func dexReadState(ctx context.Context, ad dexAdapter, engine string) (dexMemberState, error) {
	s := dexMemberState{v: map[string]string{}}
	var err error
	switch engine {
	case dexMySQL:
		err = s.mysql(ctx, ad)
	case dexPostgres:
		err = s.postgres(ctx, ad)
	case dexMongoDB:
		err = s.mongo(ctx, ad)
	case dexValkey:
		err = s.valkey(ctx, ad)
	default:
		err = fmt.Errorf("%s has no cluster state to read", engine)
	}
	return s, err
}

// dexPairs reads a two-column result as a map, its names in lower case.
func dexPairs(ctx context.Context, ad dexAdapter, sql string) (map[string]string, error) {
	_, rows, err := dexReadText(ctx, ad, "", sql)
	out := map[string]string{}
	for _, r := range rows {
		if len(r) == 2 {
			out[strings.ToLower(dexText(r[0]))] = dexText(r[1])
		}
	}
	return out, err
}

func dexNames(names ...string) string { return "'" + strings.Join(names, "','") + "'" }

func dexFirst(m map[string]string, names ...string) string {
	for _, n := range names {
		if v := m[n]; v != "" {
			return v
		}
	}
	return ""
}

func (s *dexMemberState) mysql(ctx context.Context, ad dexAdapter) error {
	vars, err := dexPairs(ctx, ad, "SHOW GLOBAL VARIABLES WHERE Variable_name IN ("+dexNames("version", "read_only", "super_read_only",
		"gtid_executed", "gtid_current_pos", "replica_parallel_workers", "slave_parallel_workers", "slave_parallel_threads",
		"wsrep_on", "wsrep_slave_threads", "wsrep_applier_threads", "group_replication_group_name")+")")
	if err != nil {
		return err
	}
	st, err := dexPairs(ctx, ad, "SHOW GLOBAL STATUS WHERE Variable_name IN ("+dexNames("Uptime", "Threads_connected", "Threads_running",
		"wsrep_cluster_status", "wsrep_cluster_size", "wsrep_cluster_state_uuid", "wsrep_cluster_conf_id", "wsrep_local_state_comment",
		"wsrep_ready", "wsrep_connected", "wsrep_last_committed", "wsrep_local_recv_queue", "wsrep_local_recv_queue_avg",
		"wsrep_local_send_queue", "wsrep_flow_control_paused", "wsrep_flow_control_sent", "wsrep_cert_deps_distance",
		"wsrep_local_cert_failures", "wsrep_local_bf_aborts")+")")
	if err != nil {
		return err
	}
	s.add("Server", "version", vars["version"])
	s.add("Server", "read_only", vars["read_only"])
	s.add("Server", "super_read_only", vars["super_read_only"])
	s.Writer = strings.EqualFold(vars["read_only"], "OFF")
	s.Role = "standalone"

	if st["wsrep_cluster_status"] != "" && !strings.EqualFold(vars["wsrep_on"], "OFF") {
		s.Role = "member"
		for _, n := range []string{"wsrep_local_state_comment", "wsrep_cluster_status", "wsrep_cluster_size", "wsrep_ready", "wsrep_connected",
			"wsrep_last_committed", "wsrep_local_recv_queue", "wsrep_local_recv_queue_avg", "wsrep_local_send_queue",
			"wsrep_flow_control_paused", "wsrep_flow_control_sent", "wsrep_cert_deps_distance", "wsrep_local_cert_failures",
			"wsrep_local_bf_aborts", "wsrep_cluster_state_uuid", "wsrep_cluster_conf_id"} {
			s.add("Galera", n, st[n])
		}
		s.add("Galera", "applier threads", dexFirst(vars, "wsrep_applier_threads", "wsrep_slave_threads"))
		q, _ := strconv.Atoi(st["wsrep_local_recv_queue"])
		if s.Lag = "in step"; q > 0 {
			s.Lag, s.Behind = fmt.Sprintf("%d write sets waiting", q), true
		}
		if c := st["wsrep_local_state_comment"]; c != "Synced" {
			s.Role, s.Lag, s.Behind = "member ("+strings.ToLower(c)+")", "", true
		}
		s.Writer = s.Writer && strings.EqualFold(st["wsrep_ready"], "ON")
	}
	if vars["group_replication_group_name"] != "" {
		s.groupReplication(ctx, ad)
	}
	s.replica(ctx, ad, vars)
	s.add("Transactions", "GTIDs executed", strings.ReplaceAll(dexFirst(vars, "gtid_executed", "gtid_current_pos"), "\n", ""))
	s.add("Load", "Threads_connected", st["threads_connected"])
	s.add("Load", "Threads_running", st["threads_running"])
	s.add("Load", "up for", dexUptime(st["uptime"]))
	return nil
}

func (s *dexMemberState) groupReplication(ctx context.Context, ad dexAdapter) {
	// MEMBER_ROLE is 8.0 and later; 5.7 names the primary in a status variable.
	_, rows, err := dexReadText(ctx, ad, "", "SELECT MEMBER_STATE, MEMBER_ROLE FROM performance_schema.replication_group_members WHERE MEMBER_ID = @@server_uuid")
	if err != nil {
		_, rows, err = dexReadText(ctx, ad, "", "SELECT m.MEMBER_STATE, IF(s.VARIABLE_VALUE = '' OR s.VARIABLE_VALUE = @@server_uuid, 'PRIMARY', 'SECONDARY') FROM performance_schema.replication_group_members m JOIN performance_schema.global_status s ON s.VARIABLE_NAME = 'group_replication_primary_member' WHERE m.MEMBER_ID = @@server_uuid")
	}
	if err != nil || len(rows) != 1 {
		return
	}
	state, role := dexText(rows[0][0]), dexText(rows[0][1])
	s.add("Group Replication", "member state", state)
	s.add("Group Replication", "member role", role)
	s.Role, s.Writer = strings.ToLower(role), role == "PRIMARY" && state == "ONLINE"
	if state != "ONLINE" {
		s.Role, s.Behind = "member ("+strings.ToLower(state)+")", true
	}
	if _, seen, err := dexReadText(ctx, ad, "", "SELECT COUNT(*) FROM performance_schema.replication_group_members WHERE MEMBER_STATE = 'ONLINE'"); err == nil && len(seen) == 1 {
		s.add("Group Replication", "members it sees online", dexText(seen[0][0]))
	}
	if _, q, err := dexReadText(ctx, ad, "", "SELECT COUNT_TRANSACTIONS_IN_QUEUE, COUNT_TRANSACTIONS_REMOTE_IN_APPLIER_QUEUE FROM performance_schema.replication_group_member_stats WHERE MEMBER_ID = @@server_uuid"); err == nil && len(q) == 1 {
		s.add("Group Replication", "waiting for certification", dexText(q[0][0]))
		s.add("Group Replication", "waiting to be applied", dexText(q[0][1]))
		if n, _ := strconv.Atoi(dexText(q[0][1])); n > 0 {
			s.Lag, s.Behind = fmt.Sprintf("%d transactions waiting", n), true
		} else if state == "ONLINE" {
			s.Lag = "in step"
		}
	}
}

// replica reads what this server replicates from. The statement's name and its columns' names
// changed in MySQL 8.0.22, and MariaDB has its own for several channels.
func (s *dexMemberState) replica(ctx context.Context, ad dexAdapter, vars map[string]string) {
	tries := []string{"SHOW REPLICA STATUS", "SHOW SLAVE STATUS"}
	if strings.Contains(strings.ToLower(vars["version"]), "mariadb") {
		tries = []string{"SHOW ALL SLAVES STATUS", "SHOW SLAVE STATUS"}
	}
	var cols []string
	var rows [][]*string
	var err error
	for _, q := range tries {
		if cols, rows, err = dexReadText(ctx, ad, "", q); err == nil {
			break
		}
	}
	if err != nil {
		s.add("Replication", "replica status", "could not be read: "+dexAsDexError(dexMySQL, err).Message)
		return
	}
	worst := int64(-1)
	for _, r := range rows {
		m := map[string]string{}
		for i, c := range cols {
			m[strings.ToLower(c)] = dexText(r[i])
		}
		ch := dexFirst(m, "channel_name", "connection_name")
		if ch == "group_replication_applier" || ch == "group_replication_recovery" {
			continue // Group Replication's own, read above
		}
		name := func(n string) string {
			if ch != "" && len(rows) > 1 {
				return n + " (" + ch + ")"
			}
			return n
		}
		io, sql := dexFirst(m, "replica_io_running", "slave_io_running"), dexFirst(m, "replica_sql_running", "slave_sql_running")
		behind := dexFirst(m, "seconds_behind_source", "seconds_behind_master")
		s.add("Replication", name("replicates from"), dexFirst(m, "source_host", "master_host"))
		s.add("Replication", name("receiving"), io)
		s.add("Replication", name("applying"), sql)
		s.add("Replication", name("seconds behind"), behind)
		s.add("Replication", name("receive error"), dexFirst(m, "last_io_error"))
		s.add("Replication", name("apply error"), dexFirst(m, "last_sql_error"))
		if s.Role == "standalone" {
			s.Role = "replica"
		}
		switch n, err := strconv.ParseInt(behind, 10, 64); {
		case sql != "Yes":
			s.Lag, s.Behind, worst = "not applying", true, math.MaxInt64
		case io != "Yes":
			if worst != math.MaxInt64 {
				s.Lag, s.Behind, worst = "not receiving", true, math.MaxInt64-1
			}
		case err == nil && n > worst && s.Lag != "not applying" && s.Lag != "not receiving":
			worst = n
			if s.Lag = "0 s behind"; n > 0 {
				s.Lag, s.Behind = fmt.Sprintf("%d s behind", n), true
			}
		}
	}
	if worst >= 0 || strings.HasPrefix(s.Role, "replica") {
		s.add("Replication", "applier workers", dexFirst(vars, "replica_parallel_workers", "slave_parallel_workers", "slave_parallel_threads"))
	} else if s.Role == "standalone" {
		// Replicas connect as a dump thread; this is the source when somebody does.
		if _, r, err := dexReadText(ctx, ad, "", "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE COMMAND LIKE 'Binlog Dump%'"); err == nil && len(r) == 1 && dexText(r[0][0]) != "0" {
			s.add("Replication", "replicas connected", dexText(r[0][0]))
			s.Role = "source"
		}
	}
}

func dexUptime(secs string) string {
	n, err := strconv.ParseInt(secs, 10, 64)
	if err != nil {
		return ""
	}
	return (time.Duration(n) * time.Second).String()
}

func (s *dexMemberState) postgres(ctx context.Context, ad dexAdapter) error {
	cols, rows, err := dexReadText(ctx, ad, "", `SELECT pg_is_in_recovery()::text AS standby,
	  current_setting('server_version') AS version,
	  CASE WHEN pg_is_in_recovery() THEN NULL ELSE pg_current_wal_lsn()::text END AS wal,
	  pg_last_wal_receive_lsn()::text AS received, pg_last_wal_replay_lsn()::text AS replayed,
	  CASE WHEN pg_is_in_recovery() THEN pg_is_wal_replay_paused()::text END AS paused,
	  round(extract(epoch FROM now() - pg_last_xact_replay_timestamp())::numeric, 1)::text AS replay_age,
	  (pg_control_checkpoint()).timeline_id::text AS timeline,
	  (pg_control_system()).system_identifier::text AS system_id,
	  current_setting('synchronous_standby_names') AS sync_names,
	  (SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend')::text AS clients,
	  date_trunc('second', now() - pg_postmaster_start_time())::text AS up`)
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return fmt.Errorf("the server returned nothing")
	}
	m := map[string]string{}
	for i, c := range cols {
		m[c] = dexText(rows[0][i])
	}
	standby := m["standby"] == "true" || m["standby"] == "t"
	s.Role, s.Writer = "primary", !standby
	if standby {
		s.Role = "replica"
	}
	s.add("Server", "version", m["version"])
	s.add("Server", "in recovery", map[bool]string{true: "yes", false: "no"}[standby])
	s.add("Server", "timeline at the last checkpoint", m["timeline"])
	s.add("Server", "system identifier", m["system_id"])
	s.add("Replication", "WAL written", m["wal"])
	if standby {
		s.add("Replication", "WAL received", m["received"])
		s.add("Replication", "WAL replayed", m["replayed"])
		s.add("Replication", "replay paused", map[string]string{"true": "yes", "t": "yes"}[m["paused"]])
		s.v["replay_age"] = m["replay_age"]
		if _, r, err := dexReadText(ctx, ad, "", "SELECT status, coalesce(sender_host, ''), coalesce(slot_name, '') FROM pg_stat_wal_receiver"); err == nil {
			if len(r) == 0 {
				s.add("Replication", "WAL receiver", "not running")
			} else {
				s.add("Replication", "WAL receiver", dexText(r[0][0]))
				s.add("Replication", "replicates from", dexText(r[0][1]))
				s.add("Replication", "slot", dexText(r[0][2]))
			}
		}
	}
	if _, r, err := dexReadText(ctx, ad, "", "SELECT string_agg(application_name || ' (' || state || ', ' || sync_state || ')', ', ' ORDER BY application_name) FROM pg_stat_replication"); err == nil && len(r) == 1 {
		s.add("Replication", "sends to", dexText(r[0][0]))
	}
	if _, r, err := dexReadText(ctx, ad, "", "SELECT count(*)::text, count(*) FILTER (WHERE NOT active)::text FROM pg_replication_slots"); err == nil && len(r) == 1 && dexText(r[0][0]) != "0" {
		s.add("Replication", "slots (unused)", dexText(r[0][0])+" ("+dexText(r[0][1])+")")
	}
	s.add("Replication", "synchronous_standby_names", m["sync_names"])
	s.add("Load", "client connections", m["clients"])
	s.add("Load", "up for", m["up"])
	return nil
}

// dexLSN reads PostgreSQL's position in the WAL.
func dexLSN(s string) (uint64, bool) {
	hi, lo, ok := strings.Cut(s, "/")
	if !ok {
		return 0, false
	}
	a, e1 := strconv.ParseUint(hi, 16, 32)
	b, e2 := strconv.ParseUint(lo, 16, 32)
	return a<<32 | b, e1 == nil && e2 == nil
}

func dexPath(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

// dexExt is a value of relaxed Extended JSON as text.
func dexExt(v any) string {
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		for k, x := range m {
			if strings.HasPrefix(k, "$") {
				return dexExt(x)
			}
		}
	}
	if m, ok := v.(map[string]any); ok {
		if t, i := m["t"], m["i"]; t != nil && i != nil {
			return dexStr(t) + ":" + dexStr(i)
		}
	}
	return dexStr(v)
}

func (s *dexMemberState) mongo(ctx context.Context, ad dexAdapter) error {
	hello, err := dexAskMongo(ctx, ad, "admin", `{"hello":1}`)
	if err != nil {
		return err
	}
	if v, err := ad.Version(ctx); err == nil {
		s.add("Server", "version", v)
	}
	if dexStr(hello["msg"]) == "isdbgrid" {
		s.Role = "mongos"
	} else if set := dexStr(hello["setName"]); set == "" {
		s.Role, s.Writer = "standalone", true
	} else {
		s.add("Replica set", "set", set)
		rs, err := dexAskMongo(ctx, ad, "admin", `{"replSetGetStatus":1}`)
		if err != nil {
			return err
		}
		var self, primary map[string]any
		ms, _ := rs["members"].([]any)
		up := 0
		for _, x := range ms {
			m, _ := x.(map[string]any)
			if b, _ := m["self"].(bool); b {
				self = m
			}
			if dexStr(m["stateStr"]) == "PRIMARY" {
				primary = m
			}
			if dexStr(m["health"]) == "1" {
				up++
			}
		}
		state := dexStr(self["stateStr"])
		s.Role, s.Writer = strings.ToLower(state), state == "PRIMARY"
		s.add("Replica set", "state", state)
		s.add("Replica set", "members it sees up", fmt.Sprintf("%d of %d", up, len(ms)))
		if s.v["primary"] = dexStr(primary["name"]); s.v["primary"] == "" {
			s.v["primary"] = "none"
		}
		s.add("Replica set", "primary it sees", s.v["primary"])
		s.add("Replica set", "syncs from", dexStr(self["syncSourceHost"]))
		s.add("Replica set", "term", dexExt(rs["term"]))
		s.add("Replica set", "last applied", dexExt(dexPath(self, "optime", "ts")))
		s.add("Replica set", "last applied at", dexExt(self["optimeDate"]))
		a, e1 := time.Parse(time.RFC3339, dexExt(self["optimeDate"]))
		b, e2 := time.Parse(time.RFC3339, dexExt(primary["optimeDate"]))
		if state == "SECONDARY" && e1 == nil && e2 == nil {
			d := b.Sub(a)
			if d < 0 {
				d = 0 // the primary was read a moment earlier
			}
			s.Lag, s.Behind = fmt.Sprintf("%.0f s behind", d.Seconds()), d > 0
		}
	}
	if ss, err := dexAskMongo(ctx, ad, "admin", `{"serverStatus":1,"metrics":0,"wiredTiger":0,"locks":0,"tcmalloc":0}`); err == nil {
		s.add("Load", "connections", dexExt(dexPath(ss, "connections", "current")))
		s.add("Load", "operations waiting", dexExt(dexPath(ss, "globalLock", "currentQueue", "total")))
		s.add("Load", "up for", dexUptime(dexExt(ss["uptime"])))
	}
	return nil
}

func dexInfo(ctx context.Context, ad dexAdapter, section string) (map[string]string, error) {
	_, rows, err := dexReadText(ctx, ad, "0", "INFO "+section)
	out := map[string]string{}
	for _, r := range rows {
		if len(r) == 3 {
			out[dexText(r[1])] = dexText(r[2])
		}
	}
	return out, err
}

func (s *dexMemberState) valkey(ctx context.Context, ad dexAdapter) error {
	rep, err := dexInfo(ctx, ad, "replication")
	if err != nil {
		return err
	}
	srv, _ := dexInfo(ctx, ad, "server")
	s.add("Server", "version", dexFirst(srv, "valkey_version", "redis_version"))
	s.Role, s.Writer = "primary", rep["role"] == "master"
	s.v["offset"] = rep["master_repl_offset"]
	if rep["role"] == "slave" {
		s.Role = "replica"
		s.v["offset"] = dexFirst(rep, "slave_repl_offset", "master_repl_offset")
		s.add("Replication", "replicates from", rep["master_host"]+":"+rep["master_port"])
		s.add("Replication", "link to its primary", rep["master_link_status"])
		s.add("Replication", "seconds since it heard from it", rep["master_last_io_seconds_ago"])
		if rep["master_link_status"] != "up" {
			s.Lag, s.Behind = "link down", true
		}
	} else {
		s.add("Replication", "replicas connected", rep["connected_slaves"])
	}
	s.add("Replication", "replication offset", s.v["offset"])
	if _, rows, err := dexReadText(ctx, ad, "0", "CLUSTER INFO"); err == nil && len(rows) == 1 {
		m := map[string]string{}
		for _, ln := range strings.Split(dexText(rows[0][0]), "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(ln), ":")
			m[k] = v
		}
		for _, n := range []string{"cluster_state", "cluster_slots_assigned", "cluster_slots_ok", "cluster_slots_pfail", "cluster_slots_fail", "cluster_known_nodes", "cluster_size", "cluster_current_epoch"} {
			s.add("Cluster", n, m[n])
		}
		if _, rows, err := dexReadText(ctx, ad, "0", "CLUSTER NODES"); err == nil && len(rows) == 1 {
			id, slots, of := dexValkeySlots(dexText(rows[0][0]))
			s.add("Cluster", "slots it holds", slots)
			s.add("Cluster", "replica of", of)
			s.v["node id"] = id
		}
	}
	mem, _ := dexInfo(ctx, ad, "memory")
	s.add("Load", "memory used", mem["used_memory_human"])
	if _, rows, err := dexReadText(ctx, ad, "0", "DBSIZE"); err == nil && len(rows) == 1 {
		s.add("Load", "keys in database 0", dexText(rows[0][0]))
	}
	s.add("Load", "up for", dexUptime(srv["uptime_in_seconds"]))
	return nil
}

// dexValkeySlots reads CLUSTER NODES for the node that answered: its id, the slots it serves and,
// for a replica, the id of its primary.
func dexValkeySlots(nodes string) (id, slots, of string) {
	for _, ln := range strings.Split(nodes, "\n") {
		f := strings.Fields(ln)
		if len(f) < 8 || !strings.Contains(f[2], "myself") {
			continue
		}
		var own []string
		for _, x := range f[8:] {
			if !strings.HasPrefix(x, "[") { // a slot on the move
				own = append(own, x)
			}
		}
		if f[3] != "-" {
			of = f[3]
		}
		return f[0], strings.Join(own, " "), of
	}
	return "", "", ""
}

// ---------------------------------------------------------------- the cluster as a whole

// dexSettle fills in what one member cannot know about itself: its distance from the writer. The
// members were not read at one instant, so a small distance is not a finding.
func dexSettle(engine string, c dexCluster, st []dexMemberState, ok []bool) {
	switch engine {
	case dexPostgres:
		var head uint64
		if c.MultiWriter {
			return // each has a WAL of its own
		}
		for i := range st {
			if v, have := dexLSN(st[i].v["WAL written"]); ok[i] && have && v > head {
				head = v
			}
		}
		for i := range st {
			at, have := dexLSN(st[i].v["WAL replayed"])
			if !ok[i] || !have {
				continue
			}
			if head == 0 {
				st[i].Lag = "no primary to compare with"
				continue
			}
			gap := uint64(0)
			if head > at {
				gap = head - at
			}
			st[i].Lag = byteSizeLabel(int64(gap)) + " behind"
			if st[i].Behind = gap > 0; gap > 0 && st[i].v["replay_age"] != "" {
				st[i].Lag += ", last commit replayed " + st[i].v["replay_age"] + " s ago"
			}
		}
	case dexValkey:
		// A replica is compared with the primary it names, by node id in a cluster.
		for i := range st {
			if !ok[i] || st[i].Role != "replica" || st[i].Lag != "" {
				continue
			}
			for j := range st {
				if !ok[j] || !st[j].Writer || c.Sharded && st[j].v["node id"] != st[i].v["replica of"] {
					continue
				}
				a, e1 := strconv.ParseInt(st[j].v["offset"], 10, 64)
				b, e2 := strconv.ParseInt(st[i].v["offset"], 10, 64)
				if e1 == nil && e2 == nil {
					gap := a - b
					if gap < 0 {
						gap = 0 // the primary was read a moment earlier
					}
					st[i].Lag, st[i].Behind = byteSizeLabel(gap)+" behind", gap > 0
				}
			}
		}
	}
}

// dexOwnState are the values that are a member's own in a healthy cluster, or that move between one
// member's read and the next.
var dexOwnState = map[string]bool{"read_only": true, "super_read_only": true, "in recovery": true, "member role": true,
	"wsrep_local_recv_queue_avg": true, "wsrep_flow_control_paused": true, "wsrep_flow_control_sent": true, "wsrep_last_committed": true,
	"wsrep_cert_deps_distance": true, "wsrep_local_cert_failures": true, "wsrep_local_bf_aborts": true, "wsrep_local_send_queue": true,
	"replicates from": true, "receiving": true, "applying": true, "seconds behind": true, "applier workers": true, "replicas connected": true,
	"WAL written": true, "WAL received": true, "WAL replayed": true, "WAL receiver": true, "slot": true, "sends to": true, "slots (unused)": true,
	"timeline at the last checkpoint": true, "state": true, "syncs from": true, "last applied": true, "last applied at": true,
	"replication offset": true, "link to its primary": true, "seconds since it heard from it": true, "slots it holds": true, "replica of": true}

var dexReLeadNum = regexp.MustCompile(`^\d+`)

// dexReadings are the remarks on a cluster's state. Each names the row it rests on.
func dexReadings(c dexCluster, st []dexMemberState, ok []bool) []dexReading {
	out := []dexReading{}
	say := func(i int, row, tone, f string, args ...any) {
		out = append(out, dexReading{Member: i, Row: row, Tone: tone, Text: fmt.Sprintf(f, args...)})
	}
	writers, read, primaries := []string{}, 0, map[string]bool{}
	uuids := map[string]bool{}
	for i, s := range st {
		if !ok[i] {
			continue
		}
		read++
		if s.Writer {
			writers = append(writers, c.Members[i].Label)
		}
		if u := s.v["wsrep_cluster_state_uuid"]; u != "" {
			uuids[u] = true
		}
		if p := s.v["primary it sees"]; p != "" {
			primaries[s.v["set"]+" "+p] = true
			if p == "none" {
				say(i, "primary it sees", "danger", "It sees no primary, so its set takes no writes.")
			}
		}
		if v := s.v["wsrep_cluster_status"]; v != "" && v != "Primary" {
			say(i, "wsrep_cluster_status", "danger", "%s: it is outside the part of the cluster that has a majority, and refuses statements.", v)
		}
		if v := s.v["wsrep_local_state_comment"]; v != "" && v != "Synced" {
			say(i, "wsrep_local_state_comment", "warning", "%s, not Synced: it is not up to date with the cluster.", v)
		}
		if n, _ := strconv.Atoi(s.v["wsrep_cluster_size"]); n > 0 && n < len(c.Members) {
			say(i, "wsrep_cluster_size", "warning", "It counts %d members, and the stack has %d running.", n, len(c.Members))
		}
		if f, _ := strconv.ParseFloat(s.v["wsrep_flow_control_paused"], 64); f >= 0.1 {
			say(i, "wsrep_flow_control_paused", "warning", "Writes were paused %.0f%% of the time since the status was last reset, waiting for a member to catch up.", f*100)
		}
		if n, _ := strconv.Atoi(s.v["wsrep_local_recv_queue"]); n > 0 {
			t := "write sets are waiting to be applied here."
			if s.v["applier threads"] == "1" {
				t = "write sets are waiting, and one thread applies them (applier threads = 1)."
			}
			say(i, "wsrep_local_recv_queue", "warning", "%d %s", n, t)
		}
		for _, f := range s.Facts {
			name, v := f.Name, f.Val
			switch {
			case strings.HasPrefix(name, "applying") && v != "Yes":
				say(i, name, "danger", "The applier is stopped, so this replica falls further behind. The error is in the row apply error, when there is one.")
			case strings.HasPrefix(name, "receiving") && v != "Yes":
				say(i, name, "danger", "It is not connected to its source (%s).", v)
			case strings.HasPrefix(name, "seconds behind"):
				if n, _ := strconv.Atoi(v); n >= 5 {
					if w := s.v["applier workers"]; w == "0" || w == "1" {
						say(i, name, "warning", "%d s behind, with one applier thread (applier workers = %s): a likely reason it lags.", n, w)
					} else {
						say(i, name, "warning", "%d s behind, with %s applier workers.", n, w)
					}
				}
			}
		}
		if s.v["replay paused"] == "yes" {
			say(i, "replay paused", "warning", "Replay is paused, so it does not move until pg_wal_replay_resume() is called.")
		}
		if s.v["WAL receiver"] == "not running" {
			say(i, "WAL receiver", "danger", "It is not receiving WAL from a primary.")
		}
		if v := s.v["cluster_state"]; v != "" && v != "ok" {
			say(i, "cluster_state", "danger", "%s: this node refuses commands for keys.", v)
		}
		if v := s.v["cluster_slots_assigned"]; v != "" && v != "16384" {
			say(i, "cluster_slots_assigned", "danger", "%s of 16384 slots are assigned. Keys in the others cannot be used.", v)
		}
		if v := s.v["link to its primary"]; v != "" && v != "up" {
			say(i, "link to its primary", "danger", "The link to its primary is %s.", v)
		}
	}
	if len(uuids) > 1 {
		say(-1, "wsrep_cluster_state_uuid", "danger", "The members report different cluster ids: they are not one cluster.")
	}
	if c.Engine == dexPostgres && !c.MultiWriter && read > 1 {
		if len(writers) > 1 {
			say(-1, "in recovery", "danger", "%s all accept writes. A streaming cluster has one primary, so their data can part ways.", strings.Join(writers, " and "))
		} else if len(writers) == 0 {
			say(-1, "in recovery", "danger", "Every member read is in recovery: none accepts writes.")
		}
	}
	if c.Kind == "psmrs" && len(primaries) > 1 {
		say(-1, "primary it sees", "warning", "The members do not agree on which is the primary.")
	}
	vers := map[string]bool{}
	for i := range st {
		if v := dexReLeadNum.FindString(st[i].v["version"]); ok[i] && v != "" {
			vers[v] = true
		}
	}
	if len(vers) > 1 {
		say(-1, "version", "info", "The members run different major versions.")
	}
	return out
}

// GET /api/dbexplorer/connections/{cid}/members
func (a *App) handleDexMembers(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	c, ok := a.dexMembersOf(w, r, ctx)
	if !ok {
		return
	}
	if r.URL.Query().Get("brief") == "1" || len(c.Members) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"cluster": c})
		return
	}
	writeJSON(w, http.StatusOK, a.dexClusterState(ctx, c))
}

func (a *App) dexClusterState(ctx context.Context, c dexCluster) map[string]any {
	fan := dexFan(ctx, a, c.Members, dexFanReadTime, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) (dexMemberState, error) {
		return dexReadState(ctx, ad, t.Conn.Engine)
	})
	st, oks, facts := make([]dexMemberState, len(fan)), make([]bool, len(fan)), make([][]dexFact, len(fan))
	for i, f := range fan {
		st[i], oks[i] = f.Val, f.Err == nil
	}
	dexSettle(c.Engine, c, st, oks)
	for i, f := range fan {
		m := &c.Members[i]
		m.Role, m.Writer, m.Lag, m.Behind, m.Error = st[i].Role, st[i].Writer, st[i].Lag, st[i].Behind, f.Err
		if f.Err != nil {
			m.Role, m.Writer = "", false
			continue
		}
		facts[i] = f.Val.Facts
	}
	rows := dexLineUp(facts, oks)
	for i := range rows {
		if rows[i].Group == "Load" || dexOwnState[rows[i].Name] {
			rows[i].Expected = "each member has its own"
		}
	}
	return map[string]any{"cluster": c, "rows": rows, "readings": dexReadings(c, st, oks), "spreadMs": dexSpread(fan)}
}
