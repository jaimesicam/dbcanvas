package main

// pktfilter.go — the filter line above every view (spec 8.9):
//
//	proto:ldap  host:intranet-01  user:testuser01  result:!0  slower:100ms  "invalidCredentials"  -proto:dns
//
// One predicate serves exchanges (and through them chains, messages and the ladder) and
// frames (the Table). Host names are the capture's node labels; an address works too.
// `!` before a value and `-` before a token both negate. A bare word or a quoted string
// is text, matched against the info line, the statement, the DN, the filter and the
// result.

import (
	"fmt"
	"strconv"
	"strings"
)

// pktFilterTerm is one token.
type pktFilterTerm struct {
	Key string          `json:"key"`
	Val string          `json:"val"`
	Neg bool            `json:"neg"`
	ips map[string]bool // host, from, to: the addresses the value names
	num float64         // slower (ms), larger (bytes), chain, conn, port
}

// pktFilter is a parsed filter line; the zero value matches everything.
type pktFilter struct {
	Terms []pktFilterTerm `json:"terms"`
}

var pktFilterKeys = map[string]bool{
	"proto": true, "host": true, "from": true, "to": true, "port": true, "tap": true, "process": true,
	"user": true, "db": true, "dn": true, "name": true,
	"result": true, "error": true, "issue": true,
	"slower": true, "larger": true,
	"chain": true, "conn": true, "text": true,
}

// pktTokens splits a filter line on spaces, keeping quoted strings whole.
func pktTokens(s string) []string {
	var out []string
	var b strings.Builder
	inQ := false
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
			b.WriteRune(r)
		case (r == ' ' || r == '\t') && !inQ:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// pktParseFilter parses a filter line. names maps addresses to node labels, so
// host:intranet-01 can be resolved to the addresses it stands for.
func pktParseFilter(s string, names map[string]string) (*pktFilter, error) {
	f := &pktFilter{}
	for _, tok := range pktTokens(strings.TrimSpace(s)) {
		t := pktFilterTerm{}
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			t.Neg, tok = true, tok[1:]
		}
		key, val := "text", tok
		if i := strings.Index(tok, ":"); i > 0 && !strings.HasPrefix(tok, "\"") {
			k := strings.ToLower(tok[:i])
			if !pktFilterKeys[k] {
				return nil, fmt.Errorf("unknown filter token %q: use one of proto, host, from, to, port, tap, process, user, db, dn, name, result, error, issue, slower, larger, chain, conn, or \"text\"", tok[:i]+":")
			}
			key, val = k, tok[i+1:]
		}
		if strings.HasPrefix(val, "!") {
			t.Neg, val = !t.Neg, val[1:]
		}
		val = strings.Trim(val, "\"")
		t.Key, t.Val = key, val
		switch key {
		case "host", "from", "to":
			t.ips = map[string]bool{}
			for ip, n := range names {
				if strings.EqualFold(n, val) {
					t.ips[ip] = true
				}
			}
			t.ips[val] = true
		case "slower":
			ms, err := pktParseDurMS(val)
			if err != nil {
				return nil, err
			}
			t.num = ms
		case "larger":
			n, err := pktParseSize(val)
			if err != nil {
				return nil, err
			}
			t.num = n
		case "chain", "conn", "port":
			n, err := strconv.Atoi(val)
			if err != nil {
				return nil, fmt.Errorf("%s: wants a number, got %q", key, val)
			}
			t.num = float64(n)
		}
		if key == "text" && val == "" {
			continue
		}
		f.Terms = append(f.Terms, t)
	}
	return f, nil
}

// pktParseDurMS reads 100ms, 1.5s, 250us or a bare number of milliseconds.
func pktParseDurMS(s string) (float64, error) {
	ls := strings.ToLower(strings.TrimSpace(s))
	mult := 1.0
	switch {
	case strings.HasSuffix(ls, "ms"):
		ls = strings.TrimSuffix(ls, "ms")
	case strings.HasSuffix(ls, "us"), strings.HasSuffix(ls, "µs"):
		ls, mult = strings.TrimSuffix(strings.TrimSuffix(ls, "us"), "µs"), 0.001
	case strings.HasSuffix(ls, "s"):
		ls, mult = strings.TrimSuffix(ls, "s"), 1000
	}
	v, err := strconv.ParseFloat(ls, 64)
	if err != nil {
		return 0, fmt.Errorf("slower: wants a duration such as 100ms or 1.5s, got %q", s)
	}
	return v * mult, nil
}

// pktParseSize reads 1kb, 2mb, 100b or a bare number of bytes.
func pktParseSize(s string) (float64, error) {
	ls := strings.ToLower(strings.TrimSpace(s))
	mult := 1.0
	for _, u := range []struct {
		suf string
		m   float64
	}{{"kb", 1 << 10}, {"mb", 1 << 20}, {"gb", 1 << 30}, {"k", 1 << 10}, {"m", 1 << 20}, {"b", 1}} {
		if strings.HasSuffix(ls, u.suf) {
			ls, mult = strings.TrimSuffix(ls, u.suf), u.m
			break
		}
	}
	v, err := strconv.ParseFloat(ls, 64)
	if err != nil {
		return 0, fmt.Errorf("larger: wants a size such as 1kb, got %q", s)
	}
	return v * mult, nil
}

func pktContainsFold(hay, needle string) bool {
	return strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
}

// pktProtoIs matches a protocol label against a filter value: mysql matches MySQL,
// mongodb matches MongoDB/oplog too.
// Engine names are accepted for their protocol: postgres and pg for PostgreSQL, mongo for
// MongoDB, redis for Valkey, krb5 for Kerberos.
func pktProtoIs(label, val string) bool {
	if a, ok := pktProtoAliases[strings.ToLower(val)]; ok {
		val = a
	}
	return strings.EqualFold(label, val) || (len(label) > len(val) && strings.EqualFold(label[:len(val)], val) && label[len(val)] == '/')
}

var pktProtoAliases = map[string]string{
	"postgres": "PostgreSQL", "pg": "PostgreSQL", "mongo": "MongoDB", "redis": "Valkey", "krb5": "Kerberos",
}

// Empty reports whether the filter admits everything.
func (f *pktFilter) Empty() bool { return f == nil || len(f.Terms) == 0 }

// MatchExchange reports whether an exchange passes every term.
func (f *pktFilter) MatchExchange(m *pktModel, x *pktExchange) bool {
	if f.Empty() {
		return true
	}
	for i := range f.Terms {
		t := &f.Terms[i]
		if f.termExchange(m, t, x) == t.Neg {
			return false
		}
	}
	return true
}

func (f *pktFilter) termExchange(m *pktModel, t *pktFilterTerm, x *pktExchange) bool {
	switch t.Key {
	case "proto":
		return pktProtoIs(x.Proto, t.Val)
	case "host":
		return t.ips[m.host(x.Client)] || t.ips[m.host(x.Server)]
	case "from":
		return t.ips[m.host(x.Client)]
	case "to":
		return t.ips[m.host(x.Server)]
	case "port":
		return pktPortOf(x.Client) == int(t.num) || pktPortOf(x.Server) == int(t.num)
	case "tap":
		return m.tapMatches(x.Taps, t.Val)
	case "process":
		// Processes are not known to the decode yet (spec 6.5): nothing matches.
		return false
	case "user":
		return x.User != "" && pktContainsFold(x.User, t.Val)
	case "db":
		return x.DB != "" && pktContainsFold(x.DB, t.Val)
	case "dn":
		return x.DN != "" && pktContainsFold(x.DN, t.Val)
	case "name":
		return x.Name != "" && pktContainsFold(x.Name, t.Val)
	case "result":
		switch strings.ToLower(t.Val) {
		case "ok", "0", "success":
			return x.Outcome == "ok"
		case "error", "noanswer", "encrypted", "answered", "open":
			return strings.EqualFold(x.Outcome, t.Val)
		}
		return strings.EqualFold(x.ErrCode, t.Val) || (x.Result != "" && pktContainsFold(x.Result, t.Val))
	case "error":
		return x.Outcome == "error" && (t.Val == "" || strings.EqualFold(x.ErrCode, t.Val) ||
			pktContainsFold(x.ErrClass, t.Val) || pktContainsFold(x.Result, t.Val))
	case "issue":
		for _, is := range x.Issues {
			if t.Val == "" || pktContainsFold(is, t.Val) {
				return true
			}
		}
		return false
	case "slower":
		return x.DurMS > t.num
	case "larger":
		return float64(x.Bytes) > t.num
	case "chain":
		return x.Chain == int(t.num)
	case "conn":
		return x.Stream == int(t.num)
	}
	// text
	for _, s := range append([]string{x.Label, x.Result, x.DN, x.Name, x.User, x.Note, x.ErrClass}, x.Parts...) {
		if s != "" && pktContainsFold(s, t.Val) {
			return true
		}
	}
	return false
}

// tapMatches reports whether a tap id or the label of the host it is on is in taps.
func (m *pktModel) tapMatches(taps []string, val string) bool {
	for _, id := range taps {
		if strings.EqualFold(id, val) {
			return true
		}
		for ip, tid := range m.in.TapOf {
			if tid == id && strings.EqualFold(m.in.Names[ip], val) {
				return true
			}
		}
	}
	return false
}

// MatchFrame reports whether a frame passes every term. Terms about where and what are
// read on the frame; terms about who and how it ended are read on its exchange.
func (f *pktFilter) MatchFrame(m *pktModel, p *pktPacket, x *pktExchange) bool {
	if f.Empty() {
		return true
	}
	for i := range f.Terms {
		t := &f.Terms[i]
		var ok bool
		switch t.Key {
		case "proto":
			ok = pktProtoIs(p.Proto, t.Val) || (x != nil && pktProtoIs(x.Proto, t.Val))
		case "host":
			ok = t.ips[pktHostOf(p.Src)] || t.ips[pktHostOf(p.Dst)]
		case "from":
			ok = t.ips[pktHostOf(p.Src)]
		case "to":
			ok = t.ips[pktHostOf(p.Dst)]
		case "port":
			ok = pktPortOf(p.Src) == int(t.num) || pktPortOf(p.Dst) == int(t.num)
		case "tap":
			var taps []string
			if p.Tap != "" {
				taps = append(taps, p.Tap)
			}
			for _, s := range p.Seen {
				taps = append(taps, s.Tap)
			}
			ok = m.tapMatches(taps, t.Val)
		case "issue":
			for _, is := range p.Issues {
				if t.Val == "" || pktContainsFold(is, t.Val) {
					ok = true
				}
			}
		case "larger":
			ok = float64(p.FrameLen) > t.num
		case "conn":
			ok = p.Stream == int(t.num)
		case "text":
			ok = pktContainsFold(p.Info, t.Val) || pktContainsFold(p.Query, t.Val) || (x != nil && f.termExchange(m, t, x))
		default:
			ok = x != nil && f.termExchange(m, t, x)
		}
		if ok == t.Neg {
			return false
		}
	}
	return true
}
