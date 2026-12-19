package main

// pktpgha_etcd.go — the JSON bodies of Patroni's etcd v3 traffic (the gRPC gateway's
// HTTP/1.1 JSON, which is what Patroni speaks: /v3/lease/keepalive, /v3/kv/put,
// /v3/kv/txn, /v3/watch …). Keys and values are base64. What a failover looks like on
// the wire, from the PostgreSQL lab of 2026-12-19 (s5):
//
//   - the leader's lease stops being kept alive; etcd revokes it internally (raft, no
//     request) and every watch stream carries DELETE …/leader at one revision;
//   - the race: a member's kv/txn "create_revision(…/leader) = 0 → put leader=me
//     with my lease", and its "succeeded": true or false;
//   - a graceful release: a txn "value(…/leader) = me → delete_range …/leader".
//
// Watch streams are opened long before any capture and are chunked: a segment holds
// "<hex>\r\n{"result":…}\r\n", so bodies are found by scanning for JSON objects rather
// than by parsing HTTP from the start.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// pktEtcdBodies finds the complete top-level JSON objects in b.
func pktEtcdBodies(b []byte) []map[string]any {
	var out []map[string]any
	for i := 0; i < len(b); i++ {
		if b[i] != '{' {
			continue
		}
		depth, inStr, esc := 0, false, false
		end := -1
		for j := i; j < len(b); j++ {
			c := b[j]
			switch {
			case esc:
				esc = false
			case inStr && c == '\\':
				esc = true
			case c == '"':
				inStr = !inStr
			case inStr:
			case c == '{':
				depth++
			case c == '}':
				depth--
			}
			if depth == 0 {
				end = j
				break
			}
		}
		if end < 0 {
			break
		}
		var m map[string]any
		if json.Unmarshal(b[i:end+1], &m) == nil {
			out = append(out, m)
		}
		i = end
	}
	return out
}

func etcdMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func etcdStr(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%.0f", v)
	case bool:
		return fmt.Sprint(v)
	}
	return ""
}

// etcdB64 decodes a base64 key or value for display.
func etcdB64(s string) string {
	if s == "" {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return s
	}
	return pktEllipsis(pktPrintable(string(b)), 120)
}

// pktEtcdBody describes the JSON in one etcd client payload, "" when there is none.
func pktEtcdBody(p *pktPacket, b []byte) string {
	var parts []string
	for _, m := range pktEtcdBodies(b) {
		if s := pktEtcdDescribe(p, m); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " | ")
}

func pktEtcdDescribe(p *pktPacket, m map[string]any) string {
	// A watch stream message: {"result":{"header":…,"events":[…]}}
	if r := etcdMap(m["result"]); r != nil {
		rev := etcdStr(etcdMap(r["header"]), "revision")
		if evs, ok := r["events"].([]any); ok {
			var out []string
			for _, e := range evs {
				em := etcdMap(e)
				kv := etcdMap(em["kv"])
				typ := etcdStr(em, "type")
				if typ == "" {
					typ = "PUT" // the enum's zero value is omitted
				}
				key := etcdB64(etcdStr(kv, "key"))
				mrev := etcdStr(kv, "mod_revision")
				if mrev == "" {
					mrev = rev
				}
				s := fmt.Sprintf("watch event %s %s (revision %s)", typ, key, mrev)
				if v := etcdStr(kv, "value"); v != "" && typ == "PUT" {
					s = fmt.Sprintf("watch event PUT %s = %s (revision %s", key, etcdB64(v), mrev)
					if l := etcdStr(kv, "lease"); l != "" {
						s += ", lease " + l
					}
					s += ")"
				}
				if strings.HasSuffix(key, "/leader") {
					if typ == "DELETE" {
						p.Issues = append(p.Issues, fmt.Sprintf(
							"Leader key deleted at revision %s — the leader's lease expired (or it released the key): every member's watch sees this, and the race for the key starts now", mrev))
					} else {
						p.Issues = append(p.Issues, fmt.Sprintf("New leader key at revision %s: %s", mrev, etcdB64(etcdStr(kv, "value"))))
					}
				}
				out = append(out, s)
			}
			if len(out) > 0 {
				return strings.Join(out, "; ")
			}
			if etcdStr(r, "created") == "true" {
				return "watch created (revision " + rev + ")"
			}
		}
		// A lease keepalive answer: {"result":{"header":…,"ID":…,"TTL":…}}
		if id := etcdStr(r, "ID"); id != "" || r["header"] != nil {
			ttl := etcdStr(r, "TTL")
			if ttl == "" || ttl == "0" {
				if id == "" {
					p.Issues = append(p.Issues, "Lease keepalive answered without a TTL — the lease no longer exists (it expired while this member was not renewing it); the member's keys under it are gone")
					return "lease keepalive answer: no TTL — the lease is gone"
				}
			}
			return fmt.Sprintf("lease %s kept alive, TTL %s s", id, ttl)
		}
	}
	// A txn request: compare / success / failure.
	if cmp, ok := m["compare"].([]any); ok {
		var conds []string
		for _, c := range cmp {
			cm := etcdMap(c)
			key := etcdB64(etcdStr(cm, "key"))
			switch etcdStr(cm, "target") {
			case "CREATE":
				conds = append(conds, fmt.Sprintf("create_revision(%s) = %s", key, pgOr(etcdStr(cm, "create_revision"), "0")))
			case "MOD":
				conds = append(conds, fmt.Sprintf("mod_revision(%s) = %s", key, pgOr(etcdStr(cm, "mod_revision"), "0")))
			case "VALUE":
				conds = append(conds, fmt.Sprintf("value(%s) = %s", key, etcdB64(etcdStr(cm, "value"))))
			default:
				conds = append(conds, fmt.Sprintf("version(%s) = %s", key, pgOr(etcdStr(cm, "version"), "0")))
			}
		}
		var ops []string
		leaderRace := false
		if succ, ok := m["success"].([]any); ok {
			for _, o := range succ {
				om := etcdMap(o)
				if put := etcdMap(om["request_put"]); put != nil {
					key := etcdB64(etcdStr(put, "key"))
					s := fmt.Sprintf("put %s = %s", key, etcdB64(etcdStr(put, "value")))
					if l := etcdStr(put, "lease"); l != "" {
						s += " (lease " + l + ")"
					}
					ops = append(ops, s)
					if strings.HasSuffix(key, "/leader") && len(conds) > 0 && strings.HasPrefix(conds[0], "create_revision(") {
						leaderRace = true
					}
				}
				if del := etcdMap(om["request_delete_range"]); del != nil {
					ops = append(ops, "delete "+etcdB64(etcdStr(del, "key")))
				}
			}
		}
		out := fmt.Sprintf("txn: if %s then %s", strings.Join(conds, " and "), strings.Join(ops, ", "))
		if leaderRace {
			out = "the leader race — " + out + " (take the key only if nobody holds it)"
		}
		return out
	}
	// A txn answer.
	if s := etcdStr(m, "succeeded"); s != "" || (m["header"] != nil && m["responses"] != nil) {
		rev := etcdStr(etcdMap(m["header"]), "revision")
		if s == "true" {
			return "txn succeeded (revision " + rev + ")"
		}
		return "txn failed — the compare did not hold (revision " + rev + "): another member got there first, or the value changed"
	}
	// Requests by shape.
	if id := etcdStr(m, "ID"); id != "" && len(m) == 1 {
		return "lease keepalive for lease " + id
	}
	if ttl := etcdStr(m, "TTL"); ttl != "" && m["key"] == nil {
		return "lease grant, TTL " + ttl + " s"
	}
	if k := etcdStr(m, "key"); k != "" {
		key := etcdB64(k)
		if v := etcdStr(m, "value"); v != "" {
			s := fmt.Sprintf("put %s = %s", key, etcdB64(v))
			if l := etcdStr(m, "lease"); l != "" {
				s += " (lease " + l + ")"
			}
			return s
		}
		if cr := etcdMap(m["create_request"]); cr != nil {
			return "watch " + etcdB64(etcdStr(cr, "key"))
		}
		return "key " + key
	}
	if cr := etcdMap(m["create_request"]); cr != nil {
		return "watch " + etcdB64(etcdStr(cr, "key"))
	}
	if h := etcdMap(m["header"]); h != nil {
		return "answer (revision " + etcdStr(h, "revision") + ")"
	}
	return ""
}
