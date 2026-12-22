package main

// Database Explorer — Across members: the readings beside the values, and what a cluster's own
// manager says about its members.
//
// A rule looks at named rows and says what they mean together. It is a remark, not a verdict: the
// rows are always on the page, and the remark names every row it compared.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// dexReading is a remark on rows of the state table: what they mean, and for which member.
type dexReading struct {
	Member int    `json:"member"` // position, -1 for the cluster as a whole
	Row    string `json:"row"`
	// With are the other rows it compared.
	With []string `json:"with,omitempty"`
	Text string   `json:"text"`
	Tone string   `json:"tone"` // warning | danger | info
}

// dexMemberRule is a rule about one member. Row is the state row it reads, without the channel a
// replica may have in it; say returns "" when there is nothing to remark.
type dexMemberRule struct {
	Row  string
	With []string
	Tone string
	Say  func(v string, s dexMemberState, c dexCluster) string
}

// dexIs is a rule on one value: bad says which values are remarked on.
func dexIs(row, tone string, bad func(v string) bool, text string) dexMemberRule {
	return dexMemberRule{Row: row, Tone: tone, Say: func(v string, _ dexMemberState, _ dexCluster) string {
		if !bad(v) {
			return ""
		}
		return strings.ReplaceAll(text, "{v}", v)
	}}
}

func dexNot(good ...string) func(string) bool {
	return func(v string) bool { return !slices.Contains(good, v) }
}
func dexAbove(n int64) func(string) bool { return func(v string) bool { return dexIntText(v) > n } }

func dexSaysNothing(v string) bool { return v != "" }

var dexMemberRules = map[string][]dexMemberRule{
	dexMySQL: {
		dexIs("wsrep_cluster_status", "danger", dexNot("Primary"), "{v}: it is outside the part of the cluster that has a majority, and refuses statements."),
		dexIs("wsrep_local_state_comment", "warning", dexNot("Synced"), "{v}, not Synced: it is not up to date with the cluster."),
		{Row: "wsrep_cluster_size", Tone: "warning", Say: func(v string, _ dexMemberState, c dexCluster) string {
			if n := dexIntText(v); n > 0 && n < int64(len(c.Members)) {
				return fmt.Sprintf("It counts %d members, and the stack has %d running.", n, len(c.Members))
			}
			return ""
		}},
		{Row: "wsrep_flow_control_paused", Tone: "warning", Say: func(v string, _ dexMemberState, _ dexCluster) string {
			if f, _ := strconv.ParseFloat(v, 64); f >= 0.1 {
				return fmt.Sprintf("Writes were paused %.0f%% of the time since the status was last reset, waiting for a member to catch up.", f*100)
			}
			return ""
		}},
		{Row: "wsrep_local_recv_queue", With: []string{"applier threads", "wsrep_cert_deps_distance"}, Tone: "warning", Say: func(v string, s dexMemberState, _ dexCluster) string {
			n, th := dexIntText(v), dexIntText(s.v["applier threads"])
			if n == 0 {
				return ""
			}
			if th == 1 {
				return fmt.Sprintf("%d write sets are waiting, and one thread applies them (applier threads = 1).", n)
			}
			if d, _ := strconv.ParseFloat(s.v["wsrep_cert_deps_distance"], 64); d > float64(th) && th > 0 {
				return fmt.Sprintf("%d write sets are waiting. About %.0f could be applied at once, and %d threads apply them.", n, d, th)
			}
			return fmt.Sprintf("%d write sets are waiting to be applied here.", n)
		}},
		dexIs("member state", "danger", dexNot("ONLINE"), "{v}: it takes no part in the group until it is ONLINE."),
		{Row: "members it sees online", Tone: "warning", Say: func(v string, _ dexMemberState, c dexCluster) string {
			if n := dexIntText(v); n < int64(len(c.Members)) {
				return fmt.Sprintf("It sees %d members online, and the stack has %d running.", n, len(c.Members))
			}
			return ""
		}},
		dexIs("waiting to be applied", "warning", dexAbove(100), "{v} transactions are waiting to be applied here. The group slows its writers when this keeps growing."),
		dexIs("applying", "danger", dexNot("Yes"), "The applier is stopped, so this replica falls further behind. The error is in the row apply error, when there is one."),
		dexIs("receiving", "danger", dexNot("Yes"), "It is not connected to its source ({v})."),
		{Row: "seconds behind", With: []string{"applier workers"}, Tone: "warning", Say: func(v string, s dexMemberState, _ dexCluster) string {
			n, w := dexIntText(v), s.v["applier workers"]
			switch {
			case n < 5:
				return ""
			case w == "0" || w == "1":
				return fmt.Sprintf("%d s behind, with one applier thread (applier workers = %s): a likely reason it lags.", n, w)
			case w != "":
				return fmt.Sprintf("%d s behind, with %s applier workers.", n, w)
			}
			return fmt.Sprintf("%d s behind.", n)
		}},
		dexIs("receive error", "danger", dexSaysNothing, "Receiving failed last with the error in this row."),
		dexIs("apply error", "danger", dexSaysNothing, "Applying failed last with the error in this row."),
		{Row: "replicates from", With: []string{"read_only"}, Tone: "warning", Say: func(_ string, s dexMemberState, c dexCluster) string {
			if s.Role == "replica" && !c.MultiWriter && strings.EqualFold(s.v["read_only"], "OFF") {
				return "It is a replica and accepts writes (read_only = OFF). A write made here is on no other member."
			}
			return ""
		}},
	},
	dexPostgres: {
		dexIs("replay paused", "warning", func(v string) bool { return v == "yes" }, "Replay is paused, so it does not move until pg_wal_replay_resume() is called."),
		dexIs("WAL receiver", "danger", func(v string) bool { return v == "not running" }, "It is not receiving WAL from a primary."),
		{Row: "slots (unused)", Tone: "warning", Say: func(v string, _ dexMemberState, _ dexCluster) string {
			if _, un, ok := strings.Cut(v, "("); ok && dexIntText(strings.TrimSuffix(un, ")")) > 0 {
				return "A replication slot nobody reads keeps its WAL on disk until it is used or dropped."
			}
			return ""
		}},
		{Row: "synchronous_standby_names", With: []string{"sends to"}, Tone: "danger", Say: func(_ string, s dexMemberState, _ dexCluster) string {
			if to := s.v["sends to"]; s.Writer && !strings.Contains(to, ", sync)") && !strings.Contains(to, ", quorum)") {
				return "A commit here waits for a synchronous standby, and none is connected."
			}
			return ""
		}},
		dexIs("Patroni state", "danger", dexNot("running", "streaming"), "Patroni has it as {v}."),
		{Row: "Patroni role", With: []string{"in recovery"}, Tone: "danger", Say: func(v string, s dexMemberState, _ dexCluster) string {
			lead := v == "master" || v == "primary" || v == "standby_leader"
			if v != "standby_leader" && lead != (s.v["in recovery"] == "no") {
				return "Patroni has it as " + v + ", and the server says in recovery = " + s.v["in recovery"] + ". One of them is out of date, as during a failover."
			}
			return ""
		}},
		dexIs("Patroni wants a restart", "warning", func(v string) bool { return v == "yes" }, "The cluster's configuration was changed and this member was not restarted."),
		dexIs("Patroni is paused", "warning", func(v string) bool { return v == "yes" }, "Automatic failover is off while the cluster is paused."),
		dexIs("repmgr has it", "danger", func(v string) bool { return strings.Contains(v, "not active") }, "repmgr has it as {v}, so it is not a candidate for failover."),
	},
	dexMongoDB: {
		dexIs("primary it sees", "danger", func(v string) bool { return v == "none" }, "It sees no primary, so its set takes no writes."),
		dexIs("state", "warning", dexNot("PRIMARY", "SECONDARY", "ARBITER"), "{v}: it does not serve reads until it is SECONDARY."),
		{Row: "members it sees up", Tone: "warning", Say: func(v string, _ dexMemberState, _ dexCluster) string {
			up, all, ok := strings.Cut(v, " of ")
			if !ok || up == all {
				return ""
			}
			if dexIntText(up)*2 <= dexIntText(all) {
				return "It sees " + v + " members up, which is not a majority, so no primary can be elected."
			}
			return "It sees " + v + " members up."
		}},
		{Row: "last applied at", With: []string{"primary it sees"}, Tone: "warning", Say: func(_ string, s dexMemberState, _ dexCluster) string {
			if n := dexIntText(dexReLeadNum.FindString(s.Lag)); n >= 10 {
				return fmt.Sprintf("The last operation it applied is %d s older than the primary's.", n)
			}
			return ""
		}},
		dexIs("operations waiting", "warning", dexAbove(10), "{v} operations are queued for a lock or a ticket."),
	},
	dexValkey: {
		dexIs("cluster_state", "danger", dexNot("ok"), "{v}: this node refuses commands for keys."),
		dexIs("cluster_slots_assigned", "danger", dexNot("16384"), "{v} of 16384 slots are assigned. Keys in the others cannot be used."),
		dexIs("cluster_slots_pfail", "warning", dexAbove(0), "{v} slots are on a node this one cannot reach."),
		dexIs("link to its primary", "danger", dexNot("up"), "The link to its primary is {v}."),
		{Row: "replicas connected", With: []string{"slots it holds"}, Tone: "info", Say: func(v string, s dexMemberState, c dexCluster) string {
			if v == "0" && s.v["slots it holds"] != "" {
				return "No replica follows it, so its slots go away with it."
			}
			if v == "0" && !c.Sharded && len(c.Members) > 1 {
				return "It is a primary, and no other member follows it."
			}
			return ""
		}},
		dexIs("Sentinel", "danger", dexNot("running"), "{v}. The other Sentinels have to agree on a failover without it."),
		{Row: "Sentinels it knows", With: []string{"Sentinels needed to agree"}, Tone: "danger", Say: func(v string, s dexMemberState, _ dexCluster) string {
			if q := dexIntText(s.v["Sentinels needed to agree"]); dexIntText(v) < q {
				return fmt.Sprintf("It knows %s Sentinels, and %d have to agree that the primary is down.", v, q)
			}
			return ""
		}},
		dexIs("Sentinel sees the primary as", "danger", dexNot("up"), "Sentinel has the primary as {v}."),
	},
}

// dexClusterRule is a rule that lines the members' values up against each other.
type dexClusterRule struct {
	Row  string
	With []string
	Tone string
	Say  func(c dexCluster, st []dexMemberState, ok []bool) string
}

// dexValues are the different values of a row among the members that were read.
func dexValues(row string, st []dexMemberState, ok []bool) []string {
	var out []string
	for i, s := range st {
		if v := s.v[row]; ok[i] && v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// dexApart is a cluster rule on a value every member should share.
func dexApart(row, tone, text string) dexClusterRule {
	return dexClusterRule{Row: row, Tone: tone, Say: func(c dexCluster, st []dexMemberState, ok []bool) string {
		if c.Mixed || len(dexValues(row, st, ok)) < 2 {
			return ""
		}
		return text
	}}
}

func dexWritersOf(c dexCluster, st []dexMemberState, ok []bool) (writers []string, read int) {
	for i, s := range st {
		if ok[i] && !c.Members[i].Router {
			read++
			if s.Writer {
				writers = append(writers, c.Members[i].Label)
			}
		}
	}
	return writers, read
}

var dexClusterRules = map[string][]dexClusterRule{
	dexMySQL: {
		dexApart("wsrep_cluster_state_uuid", "danger", "The members report different cluster ids: they are not one cluster."),
		{Row: "read_only", Tone: "danger", Say: func(c dexCluster, st []dexMemberState, ok []bool) string {
			w, read := dexWritersOf(c, st, ok)
			switch {
			case c.MultiWriter || c.Mixed || read < 2:
			case len(w) == 0:
				return "Every member read is read-only: none accepts writes."
			case len(w) > 1:
				for _, s := range st {
					if s.v["member role"] != "" {
						return "" // Group Replication can have several primaries on purpose
					}
				}
				return strings.Join(w, " and ") + " accept writes. Replication here goes one way, so their data can part ways."
			}
			return ""
		}},
		{Row: "GTIDs executed", Tone: "warning", Say: func(c dexCluster, st []dexMemberState, ok []bool) string {
			if c.MultiWriter || c.Mixed {
				return ""
			}
			var out []string
			for i, s := range st {
				// Only the transactions a replica made itself: the source's own keep arriving between one read
				// and the next.
				own := s.v["server_uuid"]
				if !ok[i] || s.Role != "replica" || own == "" {
					continue
				}
				mine := dexGTIDCount(dexGTIDs(s.v["GTIDs executed"])[own], nil)
				for j, w := range st {
					if ok[j] && w.Writer && w.Role != "replica" && mine > 0 {
						if n := dexGTIDCount(dexGTIDs(s.v["GTIDs executed"])[own], dexGTIDs(w.v["GTIDs executed"])[own]); n > 0 {
							out = append(out, fmt.Sprintf("%s holds %d of its own that %s does not have", c.Members[i].Label, n, c.Members[j].Label))
						}
						break
					}
				}
			}
			if out == nil {
				return ""
			}
			return strings.Join(out, "; ") + ". They were made on the replica, and stand in the way of a failover to it."
		}},
	},
	dexPostgres: {
		{Row: "in recovery", Tone: "danger", Say: func(c dexCluster, st []dexMemberState, ok []bool) string {
			w, read := dexWritersOf(c, st, ok)
			switch {
			case c.MultiWriter || c.Mixed || read < 2:
			case len(w) > 1:
				return strings.Join(w, " and ") + " all accept writes. A streaming cluster has one primary, so their data can part ways."
			case len(w) == 0 && len(dexValues("Patroni role", st, ok)) > 0 && slices.Contains(dexValues("Patroni role", st, ok), "standby_leader"):
				return "" // a standby cluster: it follows another one
			case len(w) == 0:
				return "Every member read is in recovery: none accepts writes."
			}
			return ""
		}},
		{Row: "system identifier", Tone: "danger", Say: func(c dexCluster, st []dexMemberState, ok []bool) string {
			if c.MultiWriter || len(dexValues("system identifier", st, ok)) < 2 {
				return ""
			}
			return "The members have different system identifiers: they are not copies of one cluster."
		}},
		dexApart("repmgr's list", "warning", "The members do not hold the same list of nodes in repmgr."),
	},
	dexMongoDB: {
		{Row: "primary it sees", With: []string{"set"}, Tone: "warning", Say: func(_ dexCluster, st []dexMemberState, ok []bool) string {
			seen := map[string]string{}
			for i, s := range st {
				p := s.v["primary it sees"]
				if !ok[i] || p == "" {
					continue
				}
				if was, have := seen[s.v["set"]]; have && was != p {
					return "The members of " + s.v["set"] + " do not agree on which is the primary."
				}
				seen[s.v["set"]] = p
			}
			return ""
		}},
	},
	dexValkey: {
		{Row: "replicates from", With: []string{"replicas connected"}, Tone: "danger", Say: func(c dexCluster, st []dexMemberState, ok []bool) string {
			if w, read := dexWritersOf(c, st, ok); !c.Sharded && read > 1 && len(w) > 1 {
				return strings.Join(w, " and ") + " are all primaries, so each takes writes of its own."
			}
			return ""
		}},
		dexApart("Sentinel names as primary", "danger", "The Sentinels do not name the same primary."),
		dexApart("cluster_known_nodes", "warning", "The nodes do not count the same number of nodes in the cluster."),
	},
}

// dexReadings are the remarks on a cluster's state.
func dexReadings(c dexCluster, st []dexMemberState, ok []bool) []dexReading {
	out := []dexReading{}
	for i, s := range st {
		if !ok[i] {
			continue
		}
		for _, r := range dexMemberRules[c.Engine] {
			for _, f := range s.Facts {
				if base, _, _ := strings.Cut(f.Name, " ("); f.Name != r.Row && base != r.Row {
					continue
				}
				if text := r.Say(f.Val, s, c); text != "" {
					var with []string
					for _, w := range r.With {
						if s.v[w] != "" {
							with = append(with, w)
						}
					}
					out = append(out, dexReading{Member: i, Row: f.Name, With: with, Tone: r.Tone, Text: text})
				}
			}
		}
	}
	for _, r := range dexClusterRules[c.Engine] {
		if text := r.Say(c, st, ok); text != "" {
			out = append(out, dexReading{Member: -1, Row: r.Row, With: r.With, Tone: r.Tone, Text: text})
		}
	}
	vers := map[string]bool{}
	for i := range st {
		if v := dexReLeadNum.FindString(st[i].v["version"]); ok[i] && v != "" {
			vers[v] = true
		}
	}
	if len(vers) > 1 {
		out = append(out, dexReading{Member: -1, Row: "version", Tone: "info", Text: "The members run different major versions."})
	}
	return out
}

// ---------------------------------------------------------------- GTID sets

type dexGTIDRange struct{ lo, hi int64 }

// dexGTIDs reads a MySQL GTID set, by the server's id and, from 8.3 on, a tag.
func dexGTIDs(set string) map[string][]dexGTIDRange {
	out := map[string][]dexGTIDRange{}
	for _, part := range strings.Split(strings.ReplaceAll(set, "\n", ""), ",") {
		f := strings.Split(strings.TrimSpace(part), ":")
		id := strings.ToLower(f[0])
		key := id
		for _, x := range f[1:] {
			a, b, isRange := strings.Cut(x, "-")
			lo, err := strconv.ParseInt(a, 10, 64)
			if err != nil {
				key = id + ":" + x // a tag: the ranges after it are its own
				continue
			}
			hi := lo
			if isRange {
				hi, _ = strconv.ParseInt(b, 10, 64)
			}
			out[key] = append(out[key], dexGTIDRange{lo, hi})
		}
	}
	return out
}

// dexGTIDCount is how many transactions are in a and not in b.
func dexGTIDCount(a, b []dexGTIDRange) int64 {
	n := int64(0)
	for _, r := range a {
		n += r.hi - r.lo + 1
		for _, x := range b {
			lo, hi := r.lo, r.hi
			if x.lo > lo {
				lo = x.lo
			}
			if x.hi < hi {
				hi = x.hi
			}
			if lo <= hi {
				n -= hi - lo + 1
			}
		}
	}
	return n
}

// ---------------------------------------------------------------- settings

// dexSettingRules say what a difference in a setting means, by engine. The row they stand on has the
// values that were compared.
var dexSettingRules = map[string]map[string]string{
	dexMySQL: {
		"innodb_buffer_pool_size":              "The smaller one reads from disk more often, so the same query is slower there.",
		"innodb_flush_log_at_trx_commit":       "Only 1 keeps every commit through a crash, and it makes writes slower.",
		"sync_binlog":                          "Only 1 keeps the binary log in step with the data through a crash, and it makes writes slower.",
		"sql_mode":                             "The same statement can succeed on one member and fail on another.",
		"transaction_isolation":                "Locks and what a transaction sees differ from member to member.",
		"innodb_lock_wait_timeout":             "A blocked statement gives up sooner on one member than on another.",
		"max_connections":                      "An application that fits on one member can be refused after a failover to another.",
		"wsrep_slave_threads":                  "The member with fewer appliers is the one that falls behind and slows the cluster.",
		"wsrep_applier_threads":                "The member with fewer appliers is the one that falls behind and slows the cluster.",
		"replica_parallel_workers":             "The replica with fewer workers applies more slowly.",
		"slave_parallel_workers":               "The replica with fewer workers applies more slowly.",
		"slave_parallel_threads":               "The replica with fewer threads applies more slowly.",
		"binlog_format":                        "Galera and row checks need ROW on every member.",
		"character_set_server":                 "A new table made without a character set gets another one after a failover.",
		"collation_server":                     "A new table made without a collation gets another one after a failover.",
		"lower_case_table_names":               "A table's name that works on one member can be unknown on another.",
		"max_allowed_packet":                   "A large row that one member takes can break replication on another.",
		"gtid_mode":                            "Replication by GTID needs the same mode on both ends.",
		"optimizer_switch":                     "The same query can get another plan.",
		"innodb_io_capacity":                   "The member with less flushes more slowly.",
		"long_query_time":                      "The slow logs of the members cannot be compared.",
		"version":                              "The members run different builds.",
		"wsrep_provider_options: gcs.fc_limit": "The member with the smaller limit pauses the cluster first.",
		"wsrep_provider_options: gcache.size":  "The member with the smaller cache has to send a full copy sooner when another one returns.",
	},
	dexPostgres: {
		"shared_buffers":              "The smaller one reads from disk more often.",
		"work_mem":                    "The same sort can stay in memory on one member and go to disk on another.",
		"max_connections":             "A standby with fewer than its primary does not start, or pauses replay.",
		"max_worker_processes":        "A standby with fewer than its primary does not start, or pauses replay.",
		"max_wal_senders":             "A standby with fewer than its primary does not start, or pauses replay.",
		"max_prepared_transactions":   "A standby with fewer than its primary does not start, or pauses replay.",
		"max_locks_per_transaction":   "A standby with fewer than its primary does not start, or pauses replay.",
		"random_page_cost":            "The same query can get another plan.",
		"effective_cache_size":        "The same query can get another plan.",
		"jit":                         "The same query can take another time.",
		"hot_standby_feedback":        "Where it is off, a long read on that standby can be cancelled by replay.",
		"max_standby_streaming_delay": "A long read is cancelled sooner on one standby than on another.",
		"synchronous_commit":          "Whether a commit waits for a standby depends on which member is the primary.",
		"wal_level":                   "Logical decoding stops working after a failover to the lower one.",
		"wal_keep_size":               "The primary that keeps less loses a slow standby sooner.",
		"shared_preload_libraries":    "An extension that works on one member is missing on another after a failover.",
		"timezone":                    "Times are shown in another zone.",
		"server_version":              "The members run different builds.",
	},
	dexMongoDB: {
		"storage.wiredTiger.engineConfig.cacheSizeGB": "The smaller one reads from disk more often.",
		"storage.oplogMinRetentionHours":              "The member that keeps less has to be copied again sooner when it returns.",
		"replication.oplogSizeMB":                     "The member with the smaller oplog has to be copied again sooner when it returns.",
		"security.authorization":                      "One member lets anybody in.",
		"net.tls.mode":                                "One member takes connections that another refuses.",
		"featureCompatibilityVersion":                 "The members do not agree on which features may be used.",
		"operationProfiling.slowOpThresholdMs":        "The slow logs of the members cannot be compared.",
		"profiler slowms":                             "The slow logs of the members cannot be compared.",
		"transactionLifetimeLimitSeconds":             "A long transaction is ended sooner on one member than on another.",
	},
	dexValkey: {
		"maxmemory":                     "The smaller one starts to evict keys, or to refuse writes, first.",
		"maxmemory-policy":              "What happens when memory is full depends on which member is the primary.",
		"appendonly":                    "The one without it loses more when it stops.",
		"appendfsync":                   "What a crash loses depends on the member.",
		"save":                          "Snapshots are taken at other times.",
		"requirepass":                   "A client that signs in on one member is refused on another.",
		"primaryauth":                   "A replica with the wrong one cannot follow its primary.",
		"masterauth":                    "A replica with the wrong one cannot follow its primary.",
		"replica-priority":              "The one with 0 is never made primary.",
		"repl-backlog-size":             "The primary with the smaller backlog sends a full copy sooner.",
		"cluster-require-full-coverage": "Some nodes stop serving when a slot is lost, and others go on.",
		"io-threads":                    "One serves more clients at once.",
		"timeout":                       "An idle client is closed sooner on one member than on another.",
	},
}

// dexSettingReading is the remark on a row of the settings table, "" when there is none.
func dexSettingReading(c dexCluster, r dexRow) string {
	if !r.Differs || r.Expected != "" {
		return ""
	}
	return dexSettingRules[c.Engine][r.Name]
}

// ---------------------------------------------------------------- the cluster's manager

// dexManagerState adds what Patroni, repmgr or Sentinel says about a member. A manager that does not
// answer is a row that says so.
func (a *App) dexManagerState(ctx context.Context, kind string, t dexTarget, ad dexAdapter, s *dexMemberState) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	switch {
	case kind == "patroni":
		a.dexPatroniState(ctx, t, s)
	case kind == "repmgr":
		dexRepmgrState(ctx, ad, s)
	case kind == "valkeycluster" && t.K8s == nil:
		doc := buildDoc(t.Stack)
		if frameByID(doc, nodeByID(doc, t.DialNodeID).FrameID).ValkeyMode == "sentinel" {
			a.dexSentinelState(ctx, t, s)
		}
	}
}

func (a *App) dexPatroniState(ctx context.Context, t dexTarget, s *dexMemberState) {
	port := patroniRESTPort
	if ref, _ := dexParseID(t.Conn.ID); ref.Shape == dexShapeAIO {
		if dep, err := a.store.GetDeployment(t.Stack.ID, ref.Target); err == nil {
			if m, ok := aioFindInstance(dep, ref.Extra); ok && m.Ports.REST > 0 {
				port = m.Ports.REST
			}
		}
	}
	t.Port = port
	addr, err := a.dexNodeAddr(ctx, t)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/patroni", nil)
	if err != nil {
		return
	}
	res, err := a.stackHTTPClient(t.Conn.StackID, t.ContainerID, 4*time.Second).Do(req)
	if err != nil {
		s.add("Patroni", "Patroni state", "not answering")
		return
	}
	defer res.Body.Close()
	var p map[string]any
	if json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<20)).Decode(&p) != nil {
		return
	}
	dexPatroniFacts(p, s)
}

// dexPatroniFacts reads Patroni's GET /patroni.
func dexPatroniFacts(p map[string]any, s *dexMemberState) {
	yes := func(k string) string {
		if b, _ := p[k].(bool); b {
			return "yes"
		}
		return ""
	}
	s.add("Patroni", "Patroni state", dexStr(p["state"]))
	s.add("Patroni", "Patroni role", dexStr(p["role"]))
	s.add("Patroni", "Patroni timeline", dexExt(p["timeline"]))
	s.add("Patroni", "Patroni wants a restart", yes("pending_restart"))
	s.add("Patroni", "Patroni is paused", yes("pause"))
	if tags, ok := p["tags"].(map[string]any); ok && len(tags) > 0 {
		b, _ := json.Marshal(tags)
		s.add("Patroni", "Patroni tags", string(b))
	}
	if x, _ := p["role"].(string); x == "standby_leader" {
		s.Role = "standby leader"
	}
}

func dexRepmgrState(ctx context.Context, ad dexAdapter, s *dexMemberState) {
	_, rows, err := dexReadText(ctx, ad, "repmgr", "SELECT node_name, type, active::text, coalesce((SELECT u.node_name FROM repmgr.nodes u WHERE u.node_id = n.upstream_node_id), ''), priority::text, node_id::text = coalesce((SELECT setting FROM pg_settings WHERE name = 'repmgr.node_id'), '') FROM repmgr.nodes n ORDER BY node_id")
	if err != nil {
		return // no repmgr database on this server
	}
	var list []string
	for _, r := range rows {
		x := dexText(r[0]) + " (" + dexText(r[1]) + map[bool]string{true: "", false: ", not active"}[strings.HasPrefix(dexText(r[2]), "t")]
		if up := dexText(r[3]); up != "" {
			x += ", follows " + up
		}
		list = append(list, x+")")
	}
	s.add("repmgr", "repmgr's list", strings.Join(list, ", "))
}

// dexSentinelState asks the Sentinel that runs beside a member.
func (a *App) dexSentinelState(ctx context.Context, t dexTarget, s *dexMemberState) {
	t.Port = valkeySentinelPort
	addr, err := a.dexNodeAddr(ctx, t)
	if err != nil {
		return
	}
	c, err := dexRESPDial(ctx, a.stackNodeDial(t.Conn.StackID, t.ContainerID), addr, t.Pass, 0)
	if err != nil {
		s.add("Sentinel", "Sentinel", "not answering")
		return
	}
	defer c.Close()
	v, err := c.do(ctx, "SENTINEL", "MASTERS")
	if err != nil || v.Kind == dexRESPError {
		s.add("Sentinel", "Sentinel", "not answering")
		return
	}
	s.add("Sentinel", "Sentinel", "running")
	for _, m := range v.Items {
		dexSentinelFacts(dexRESPFields(m), s)
	}
}

// dexRESPFields reads a reply of names and values, which is a flat array before RESP3.
func dexRESPFields(v dexRESPValue) map[string]string {
	out := map[string]string{}
	for i := 0; i+1 < len(v.Items); i += 2 {
		out[v.Items[i].text()] = v.Items[i+1].text()
	}
	for _, p := range v.Pairs {
		out[p.Key.text()] = p.Value.text()
	}
	return out
}

func dexSentinelFacts(m map[string]string, s *dexMemberState) {
	s.add("Sentinel", "Sentinel names as primary", m["ip"]+":"+m["port"])
	flags, down := strings.Split(m["flags"], ","), "up"
	switch {
	case slices.Contains(flags, "o_down"):
		down = "down, and enough Sentinels agree"
	case slices.Contains(flags, "s_down"):
		down = "down, by its own count"
	}
	s.add("Sentinel", "Sentinel sees the primary as", down)
	s.add("Sentinel", "Sentinels it knows", strconv.FormatInt(dexIntText(m["num-other-sentinels"])+1, 10))
	s.add("Sentinel", "Sentinels needed to agree", m["quorum"])
	s.add("Sentinel", "replicas Sentinel knows", m["num-slaves"])
}
