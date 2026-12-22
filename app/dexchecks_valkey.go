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

// What the Valkey checks (dexchecks/valkey.yaml) need beside their commands: the replies that are
// lists of lists (SLOWLOG, CLIENT LIST, command statistics) are turned into tables here, and what
// the keys are is read from a sample (dexValkeySample).

func dexValkeyArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// ---------------------------------------------------------------- replies as tables

// dexCheckShapes turn a reply into a table, by the name a check gives in Shape.
var dexCheckShapes = map[string]func(dexResultSet) (dexResultSet, error){
	"innodb": dexShapeInnodb, "keyspace": dexShapeKeyspace, "stats": dexShapeStats, "errors": dexShapeErrors, "slowlog": dexShapeSlowlog,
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
	return dexShapeCounted(set, "calls", "usec", "usec_per_call", "rejected_calls", "failed_calls")
}

func dexShapeErrors(set dexResultSet) (dexResultSet, error) { return dexShapeCounted(set, "count") }

func dexShapeCounted(set dexResultSet, cols ...string) (dexResultSet, error) {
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
			if dexObserves(e[5].text()) {
				continue
			}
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
		if m["id"] == "" || dexObserves(m["name"]) {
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
	var out []dexVKKey
	// Each shard of a cluster gives an equal part.
	err := dexVKEach(ctx, c, func(c *dexRESPConn, _, shards int) error {
		keys, err := dexVKSampleOne(ctx, c, dexVKSampleMax/shards)
		out = append(out, keys...)
		return err
	})
	return out, err
}

func dexVKSampleOne(ctx context.Context, c *dexRESPConn, max int) ([]dexVKKey, error) {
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
			if seen[k] || len(out) >= max {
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
		if cursor == "0" || len(out) >= max {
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
	largest                dexVKKey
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
		if k.bytes > g.largest.bytes {
			g.largest = k
		}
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

// dexVKLargest is the largest sampled key of each prefix, largest first.
func dexVKLargest(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	gs, err := dexValkeyGroups(ctx, ad, database)
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].largest.bytes > gs[j].largest.bytes })
	out := dexTableSet("prefix", "key", "type", "kb:number", "average_kb:number", "sampled_keys:integer")
	for i, g := range gs {
		if i >= 10 {
			break
		}
		if g.largest.bytes > 0 {
			out.Rows = append(out.Rows, []any{g.prefix, g.largest.name, g.largest.typ, dexKB(g.largest.bytes), dexKB(g.bytes / g.keys), g.keys})
		}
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
