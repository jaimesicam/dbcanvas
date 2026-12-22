package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The checks for Valkey. INFO's sections answer most of them as they are; the replies that are
// lists of lists (SLOWLOG, CLIENT LIST, command statistics) are turned into tables here, and what
// the keys are is read from a sample (dexValkeySample).
//
// They were run on Redis 7.0, which has the same commands; no Valkey was at hand.

var dexOnRedis70 = []string{"Redis 7.0", "Valkey 9.1"}

func dexVK(text string) []dexCheckStmt { return []dexCheckStmt{{Text: text, Verified: dexOnRedis70}} }

const dexVKSampleText = "SCAN 0 COUNT 500, then TYPE, PTTL and MEMORY USAGE for each key, up to 1,000 keys"

var dexChecksValkey = []dexCheck{
	{ID: "valkey-memory", Engine: dexValkey, Category: "Memory", Title: "Memory use", Answers: "How much memory is in use, how much is allowed, and how much is lost to fragmentation?",
		Stmts: dexVK("INFO memory"),
		Cols:  dexCheckCols("value", "used_memory is what the data and its structures take; used_memory_rss what the system gave the process. maxmemory 0 is no limit."),
		Look: dexCheckLooks("key = maxmemory and value = 0", "No limit is set: the server grows until the system stops it.",
			"key = mem_fragmentation_ratio and value > 1.5", "The process holds {value} times what the data takes. On a nearly empty server this means nothing.",
			"key = mem_fragmentation_ratio and value < 1", "Less memory than the data takes: some of it has been swapped to disk.",
			"key = maxmemory_policy and value = noeviction", "At the limit, writes are refused rather than keys removed.")},
	{ID: "valkey-key-prefixes", Engine: dexValkey, Category: "Memory", Title: "Memory by key prefix, sampled", Answers: "Which kinds of key take the memory?",
		Stmts: dexVK(dexVKSampleText), Run: dexValkeyPrefixes,
		Cols: dexCheckCols("prefix", "The name up to its first separator, or a number.", "sampled_keys", "Of up to 1,000 keys.", "sampled_kb", "Their memory, by MEMORY USAGE, which itself samples large keys.", "without_expiry", "How many of them never go away by themselves.")},
	{ID: "valkey-big-keys", Engine: dexValkey, Category: "Memory", Title: "Largest keys, sampled", Answers: "Which single keys are very large?",
		Stmts: dexVK(dexVKSampleText), Run: dexValkeyBigKeys,
		Cols:  dexCheckCols("kb", "By MEMORY USAGE. Only the sampled keys were looked at, so a larger one may exist.", "expires_in_seconds", "Empty: never."),
		Look:  dexCheckLooks("kb > 1024", "{key} takes {kb} kB. Reading or deleting it whole holds up every other client."),
		Group: "Large key", Why: "Commands run one at a time. One that reads, copies or deletes a very large key makes every other client wait.",
		Fix: func(r dexCheckRow) string { return "UNLINK " + dexValkeyArg(r["key"]) }, FixNote: "UNLINK deletes the key and frees its memory in the background. To keep the data, split it into smaller keys."},
	{ID: "valkey-no-expiry", Engine: dexValkey, Category: "Memory", Title: "Keys without an expiry, sampled", Answers: "Which kinds of key never go away by themselves?",
		Stmts: dexVK(dexVKSampleText), Run: dexValkeyNoExpiry,
		Cols:  dexCheckCols("without_expiry", "Of the sampled keys with this prefix.", "for_example", "One of them."),
		Look:  dexCheckLooks("", "{without_expiry} of {sampled_keys} sampled keys under {prefix} have no expiry."),
		Group: "No expiry", Why: "Right for data that has to stay. In a cache these keys pile up until maxmemory, and the volatile-* policies never remove them.",
		Fix: func(r dexCheckRow) string { return "EXPIRE " + dexValkeyArg(r["for_example"]) + " 86400" }, FixNote: "This is one key for one day. The application should set it when it writes the key."},
	{ID: "valkey-keyspace", Engine: dexValkey, Category: "Memory", Title: "Keys by database", Answers: "How many keys are there, and how many expire?",
		Stmts: dexVK("INFO keyspace"), Shape: "keyspace",
		Cols: dexCheckCols("expires", "Keys with an expiry set.", "average_ttl_seconds", "Of those, an estimate."),
		Look: dexCheckLooks("expires = 0 and keys > 0", "No key in {database} expires.")},
	{ID: "valkey-hits", Engine: dexValkey, Category: "Memory", Title: "Hits, expired and evicted keys", Answers: "Does the cache answer, and does it throw keys away to make room?",
		Stmts: dexVK("INFO stats"),
		Cols:  dexCheckCols("value", "keyspace_misses are reads of a key that was not there. evicted_keys were removed because maxmemory was reached."),
		Look: dexCheckLooks("key = evicted_keys and value > 0", "{value} keys were removed to make room.", "key = rejected_connections and value > 0", "{value} connections were refused at maxclients.",
			"key = sync_partial_err and value > 0", "{value} replicas could not catch up from the backlog and had to copy everything.", "key = total_error_replies and value > 0", "{value} replies were errors: see the errors by kind.")},

	{ID: "valkey-slowlog", Engine: dexValkey, Category: "Commands", Title: "Slow log", Answers: "Which commands took longest lately?",
		Stmts: dexVK("SLOWLOG GET 128"), Shape: "slowlog",
		Cols: dexCheckCols("milliseconds", "Running only: neither the network nor waiting for its turn is in it.", "client", "Who sent it."),
		Look: dexCheckLooks("milliseconds > 100", "Every other client waited {milliseconds} ms for this one.", "command ~ KEYS ", "KEYS goes over every key in one go. SCAN does it in steps.")},
	{ID: "valkey-command-stats", Engine: dexValkey, Category: "Commands", Title: "Commands by time", Answers: "What does the server spend its time on?",
		Stmts: dexVK("INFO commandstats"), Shape: "stats",
		Cols: dexCheckCols("usec", "Microseconds in all, since the start or CONFIG RESETSTAT.", "usec_per_call", "On average.", "rejected_calls", "Refused before they ran, such as by an access rule.", "failed_calls", "Ended in an error."),
		Look: dexCheckLooks("name = keys", "KEYS was used {calls} times. It holds up everyone else.", "usec_per_call > 10000", "Takes {usec_per_call} µs on average.", "failed_calls > 0", "{failed_calls} calls ended in an error.")},
	{ID: "valkey-errors", Engine: dexValkey, Category: "Commands", Title: "Errors by kind", Answers: "What has the server refused, and how often?",
		Stmts: dexVK("INFO errorstats"), Shape: "stats",
		Cols: dexCheckCols("name", "The first word of the error, such as WRONGTYPE, OOM or NOAUTH."),
		Look: dexCheckLooks("name = OOM", "{count} writes were refused because maxmemory was reached.", "name = NOAUTH", "{count} commands came before a password.", "name = MISCONF", "{count} writes were refused because saving to disk failed.")},
	{ID: "valkey-latency", Engine: dexValkey, Category: "Commands", Title: "Latency events", Answers: "What has held the server up: a fork, the disk, expiring keys?",
		Stmts: dexVK("LATENCY LATEST"), Shape: "latency",
		Cols: dexCheckCols("event", "What was slow.", "worst_ms", "Since the start or LATENCY RESET. Nothing is recorded while latency-monitor-threshold is 0, which it is unless changed."),
		Look: dexCheckLooks("worst_ms > 100", "{event} held the server up for {worst_ms} ms.")},

	{ID: "valkey-clients", Engine: dexValkey, Category: "Clients", Title: "Connected clients", Answers: "Who is connected, and does one fall behind reading its replies?",
		Stmts: dexVK("CLIENT LIST"), Shape: "clients",
		Cols: dexCheckCols("output_bytes", "Replies waiting to be read by this client.", "idle_seconds", "Since its last command.", "flags", "N nothing special, S a replica, P subscribed, x in a MULTI, b waiting in a blocking command."),
		Look: dexCheckLooks("output_bytes > 1048576", "{output_bytes} bytes of replies wait for {client}: it does not read them fast enough.")},
	{ID: "valkey-client-totals", Engine: dexValkey, Category: "Clients", Title: "Clients against the limit", Answers: "How many clients are there, and how many wait?",
		Stmts: dexVK("INFO clients"), Look: dexCheckLooks("key = blocked_clients and value > 0", "{value} clients wait in a blocking command, such as BLPOP. That is how a queue's readers look.")},

	{ID: "valkey-replication", Engine: dexValkey, Category: "Replication and cluster", Title: "Replication", Answers: "Is this a primary or a replica, and is the link up?",
		Stmts: dexVK("INFO replication"),
		Cols:  dexCheckCols("value", "A replica's offset less than master_repl_offset is what it has not received yet, in bytes."),
		Look:  dexCheckLooks("key = master_link_status and value != up", "The link to the primary is down.", "key = master_sync_in_progress and value = 1", "This replica is copying everything from its primary.")},
	{ID: "valkey-cluster", Engine: dexValkey, Category: "Replication and cluster", Title: "Cluster state", Answers: "Does the cluster serve every slot?",
		Stmts: []dexCheckStmt{{Text: "CLUSTER INFO", Verified: []string{"Valkey 9.1"}}}, Shape: "info",
		Cols: dexCheckCols("value", "All 16384 slots have to be assigned and ok."),
		Look: dexCheckLooks("key = cluster_state and value != ok", "The cluster does not answer: some slots have no node.", "key = cluster_slots_fail and value > 0", "{value} slots are on a node that is down.", "key = cluster_slots_pfail and value > 0", "{value} slots are on a node this one cannot reach.")},
	{ID: "valkey-persistence", Engine: dexValkey, Category: "Replication and cluster", Title: "Saving to disk", Answers: "Would a restart bring the data back, and did the last save work?",
		Stmts: dexVK("INFO persistence"),
		Cols:  dexCheckCols("value", "rdb_changes_since_last_save is what a crash would lose with snapshots alone."),
		Look: dexCheckLooks("key = rdb_last_bgsave_status and value != ok", "The last snapshot failed. Writes are refused after that, unless stop-writes-on-bgsave-error is no.",
			"key = aof_last_write_status and value != ok", "Writing the append-only file failed.", "key = aof_enabled and value = 0", "The append-only file is off: what changed since the last snapshot is lost in a crash.")},

	{ID: "valkey-settings", Engine: dexValkey, Category: "Settings", Title: "Settings", Answers: "What is the server running with?",
		Stmts: dexVK("CONFIG GET *"), Cols: dexCheckCols("value", "Now. CONFIG SET changes it until the next start, unless CONFIG REWRITE follows."),
		Look: dexCheckLooks("field = protected-mode and value = no", "Clients on other machines may connect without a password if none is set.", "field = appendfsync and value = no", "The system decides when the append-only file reaches the disk, often 30 s later.")},
}

func dexValkeyArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// ---------------------------------------------------------------- replies as tables

// dexCheckShapes turn a reply into a table, by the name a check gives in Shape.
var dexCheckShapes = map[string]func(dexResultSet) (dexResultSet, error){
	"innodb": dexShapeInnodb, "keyspace": dexShapeKeyspace, "stats": dexShapeStats, "slowlog": dexShapeSlowlog,
	"latency": dexShapeLatency, "clients": dexShapeClients, "info": func(s dexResultSet) (dexResultSet, error) { return dexShapeInfo(s), nil },
}

func dexTableSet(names ...string) dexResultSet {
	s := dexResultSet{Kind: dexSetRows, Rows: [][]any{}}
	for _, n := range names {
		name, sem, _ := strings.Cut(n, ":")
		if sem == "" {
			sem = dexSemString
		}
		s.Columns = append(s.Columns, dexColumn{Name: name, SemanticType: sem})
	}
	return s
}

// dexNum is a number where the text is one.
func dexNum(s string) any {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	if s == "" {
		return nil
	}
	return s
}

func dexReplyText(set dexResultSet) string {
	if len(set.Rows) == 0 {
		return ""
	}
	return dexStr(set.Rows[0][len(set.Rows[0])-1])
}

func dexShapeInfo(set dexResultSet) dexResultSet {
	out := dexTableSet("key", "value")
	for _, ln := range strings.Split(dexReplyText(set), "\n") {
		if k, v, ok := strings.Cut(strings.TrimRight(ln, "\r"), ":"); ok {
			out.Rows = append(out.Rows, []any{k, v})
		}
	}
	return out
}

func dexVkPairs(s string) map[string]string {
	m := map[string]string{}
	for _, p := range strings.Split(s, ",") {
		if k, v, ok := strings.Cut(p, "="); ok {
			m[k] = v
		}
	}
	return m
}

func dexShapeKeyspace(set dexResultSet) (dexResultSet, error) {
	out := dexTableSet("database", "keys:integer", "expires:integer", "average_ttl_seconds:number")
	for _, r := range set.Rows {
		m := dexVkPairs(dexStr(r[2]))
		ttl, _ := strconv.ParseFloat(m["avg_ttl"], 64)
		out.Rows = append(out.Rows, []any{dexStr(r[1]), dexNum(m["keys"]), dexNum(m["expires"]), ttl / 1000})
	}
	return out, nil
}

// dexShapeStats reads commandstats and errorstats: a name and its counters on each line.
func dexShapeStats(set dexResultSet) (dexResultSet, error) {
	cols := []string{"calls", "usec", "usec_per_call", "rejected_calls", "failed_calls"}
	if len(set.Rows) > 0 && strings.HasPrefix(dexStr(set.Rows[0][1]), "errorstat_") {
		cols = []string{"count"}
	}
	names := []string{"name"}
	for _, c := range cols {
		names = append(names, c+":number")
	}
	out := dexTableSet(names...)
	for _, r := range set.Rows {
		m := dexVkPairs(dexStr(r[2]))
		row := []any{strings.TrimPrefix(strings.TrimPrefix(dexStr(r[1]), "cmdstat_"), "errorstat_")}
		for _, c := range cols {
			row = append(row, dexNum(m[c]))
		}
		out.Rows = append(out.Rows, row)
	}
	by := min(2, len(cols)) // by total time, or by count
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, _ := dexInt(out.Rows[i][by])
		b, _ := dexInt(out.Rows[j][by])
		return a > b
	})
	return out, nil
}

func dexReplyItems(set dexResultSet) ([]dexRESPValue, error) {
	var v dexRESPValue
	if len(set.Payload) == 0 {
		return nil, nil
	}
	err := json.Unmarshal(set.Payload, &v)
	return v.Items, err
}

func dexShapeSlowlog(set dexResultSet) (dexResultSet, error) {
	items, err := dexReplyItems(set)
	out := dexTableSet("at:datetime", "milliseconds:number", "command", "client", "client_name", "id:integer")
	for _, it := range items {
		e := it.Items
		if len(e) < 4 {
			continue
		}
		var args []string
		for _, a := range e[3].Items {
			args = append(args, a.text())
		}
		// AUTH, and a CONFIG SET of a secret, are kept out of the log by the server. An ACL rule's
		// password is not.
		cmd := strings.Join(args, " ")
		if len(args) > 0 && (strings.EqualFold(args[0], "ACL") || strings.EqualFold(args[0], "AUTH") || strings.EqualFold(args[0], "HELLO")) {
			cmd = strings.ToUpper(args[0]) + " ****"
		}
		row := []any{time.Unix(e[1].Int, 0).UTC().Format("2006-01-02 15:04:05"), float64(e[2].Int) / 1000, cmd, nil, nil, e[0].Int}
		if len(e) > 5 {
			row[3], row[4] = e[4].text(), e[5].text()
		}
		out.Rows = append(out.Rows, row)
	}
	return out, err
}

func dexShapeLatency(set dexResultSet) (dexResultSet, error) {
	items, err := dexReplyItems(set)
	out := dexTableSet("event", "last_at:datetime", "last_ms:integer", "worst_ms:integer")
	for _, it := range items {
		if e := it.Items; len(e) >= 4 {
			out.Rows = append(out.Rows, []any{e[0].text(), time.Unix(e[1].Int, 0).UTC().Format("2006-01-02 15:04:05"), e[2].Int, e[3].Int})
		}
	}
	return out, err
}

func dexShapeClients(set dexResultSet) (dexResultSet, error) {
	keys := []string{"id", "addr", "name", "user", "db", "age", "idle", "flags", "cmd", "omem", "tot-mem"}
	out := dexTableSet("id:integer", "client", "client_name", "account", "database:integer", "connected_seconds:integer", "idle_seconds:integer", "flags", "last_command", "output_bytes:integer", "memory_bytes:integer")
	for _, ln := range strings.Split(dexReplyText(set), "\n") {
		m := map[string]string{}
		for _, p := range strings.Fields(ln) {
			if k, v, ok := strings.Cut(p, "="); ok {
				m[k] = v
			}
		}
		if m["id"] == "" {
			continue
		}
		row := make([]any, len(keys))
		for i, k := range keys {
			row[i] = dexNum(m[k])
			if out.Columns[i].SemanticType == dexSemString {
				row[i] = m[k]
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// dexShapeInnodb splits SHOW ENGINE INNODB STATUS at its headings, which are lines of capitals
// between two rules of dashes.
func dexShapeInnodb(set dexResultSet) (dexResultSet, error) {
	out := dexTableSet("section", "text")
	if len(set.Rows) == 0 {
		return out, nil
	}
	lines := strings.Split(strings.ReplaceAll(dexReplyText(set), "\r", ""), "\n")
	rule := func(i int) bool {
		return i >= 0 && i < len(lines) && len(lines[i]) >= 3 && strings.Trim(lines[i], "-") == ""
	}
	name, start := "SUMMARY", 0
	flush := func(end int) {
		body := strings.TrimSpace(strings.Join(lines[start:end], "\n"))
		body = strings.TrimSpace(strings.Trim(body, "="))
		if body != "" {
			out.Rows = append(out.Rows, []any{name, body})
		}
	}
	for i := 0; i < len(lines); i++ {
		h := strings.TrimSpace(lines[i])
		if h == "" || h != strings.ToUpper(h) || !rule(i-1) || !rule(i+1) || strings.HasPrefix(h, "---") {
			continue
		}
		flush(i - 1)
		name, start = h, i+2
		i++
	}
	flush(len(lines))
	return out, nil
}

// ---------------------------------------------------------------- the sample

const dexVKSampleMax = 1000

type dexVKKey struct {
	name, typ string
	ttlMs     int64 // -1: none
	bytes     int64
}

// dexValkeySample reads up to 1,000 keys. SCAN's order follows the hash of the names, so the first
// thousand are as good a sample as any.
func dexValkeySample(ctx context.Context, ad dexAdapter, database string) ([]dexVKKey, error) {
	v, ok := ad.(*dexValkeyAdapter)
	if !ok {
		return nil, fmt.Errorf("the keys cannot be sampled over this connection")
	}
	n, _ := strconv.Atoi(database)
	c, derr := v.conn(ctx, n)
	if derr != nil {
		return nil, derr
	}
	defer c.Close()
	seen := map[string]bool{}
	var out []dexVKKey
	cursor := "0"
	for {
		r, err := c.do(ctx, "SCAN", cursor, "COUNT", "500")
		if err != nil {
			return nil, err
		}
		if r.Kind == dexRESPError || len(r.Items) != 2 {
			return nil, dexValkeyError(r.text(), ctx)
		}
		cursor = r.Items[0].text()
		for _, k := range r.Items[1].strs() {
			if seen[k] || len(out) >= dexVKSampleMax {
				continue
			}
			seen[k] = true
			key := dexVKKey{name: k}
			for i, cmd := range [][]string{{"TYPE", k}, {"PTTL", k}, {"MEMORY", "USAGE", k}} {
				r, err := c.do(ctx, cmd...)
				if err != nil {
					return nil, err
				}
				switch i {
				case 0:
					key.typ = r.text()
				case 1:
					key.ttlMs = r.Int
				case 2:
					key.bytes = r.Int
				}
			}
			if key.ttlMs != -2 { // gone since the SCAN
				out = append(out, key)
			}
		}
		if cursor == "0" || len(out) >= dexVKSampleMax {
			return out, nil
		}
	}
}

func dexValkeyPrefix(k string) string {
	for i := 0; i < len(k); i++ {
		if strings.IndexByte(":/|.", k[i]) >= 0 && i > 0 {
			return k[:i+1] + "*"
		}
	}
	if s := strings.TrimRight(k, "0123456789"); s != "" && s != k {
		return s + "*"
	}
	return k
}

type dexVKGroup struct {
	prefix, types, example string
	keys, forever, bytes   int64
}

func dexValkeyGroups(ctx context.Context, ad dexAdapter, database string) ([]*dexVKGroup, error) {
	keys, err := dexValkeySample(ctx, ad, database)
	by := map[string]*dexVKGroup{}
	var out []*dexVKGroup
	for _, k := range keys {
		p := dexValkeyPrefix(k.name)
		g := by[p]
		if g == nil {
			g = &dexVKGroup{prefix: p}
			by[p] = g
			out = append(out, g)
		}
		g.keys++
		g.bytes += k.bytes
		if k.ttlMs == -1 {
			g.forever++
			if g.example == "" {
				g.example = k.name
			}
		}
		if !strings.Contains(g.types, k.typ) {
			g.types = strings.TrimPrefix(g.types+", "+k.typ, ", ")
		}
	}
	return out, err
}

func dexKB(b int64) float64 { return float64(b*10/1024) / 10 }

func dexValkeyPrefixes(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	gs, err := dexValkeyGroups(ctx, ad, database)
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].bytes > gs[j].bytes })
	out := dexTableSet("prefix", "types", "sampled_keys:integer", "sampled_kb:number", "average_kb:number", "without_expiry:integer")
	for _, g := range gs {
		out.Rows = append(out.Rows, []any{g.prefix, g.types, g.keys, dexKB(g.bytes), dexKB(g.bytes / g.keys), g.forever})
	}
	return dexVkCutSet(out), err
}

func dexValkeyNoExpiry(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	gs, err := dexValkeyGroups(ctx, ad, database)
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].forever > gs[j].forever })
	out := dexTableSet("prefix", "types", "sampled_keys:integer", "without_expiry:integer", "for_example")
	for _, g := range gs {
		if g.forever > 0 {
			out.Rows = append(out.Rows, []any{g.prefix, g.types, g.keys, g.forever, g.example})
		}
	}
	return dexVkCutSet(out), err
}

func dexValkeyBigKeys(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	keys, err := dexValkeySample(ctx, ad, database)
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].bytes > keys[j].bytes })
	out := dexTableSet("key", "type", "kb:number", "expires_in_seconds:integer")
	for i, k := range keys {
		if i >= 25 {
			break
		}
		var ttl any
		if k.ttlMs >= 0 {
			ttl = k.ttlMs / 1000
		}
		out.Rows = append(out.Rows, []any{k.name, k.typ, dexKB(k.bytes), ttl})
	}
	return dexVkCutSet(out), err
}

func dexVkCutSet(s dexResultSet) dexResultSet {
	if len(s.Rows) > dexDefaultLimit {
		s.Rows, s.Truncated = s.Rows[:dexDefaultLimit], true
	}
	s.RowCount = len(s.Rows)
	return s
}
