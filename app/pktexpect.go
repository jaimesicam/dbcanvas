package main

// pktexpect.go — expectations on a capture (spec 10.2, 10.3).
//
// An expectation is a line that is seen or not seen when the capture ends: a chain's
// outcome or duration, an exchange's result, a count of round trips, "no reset", "no
// secret in the clear". Recipes carry them, the page shows Expected against seen as
// Query Runner does, and `dbcanvas packets run` exits 0 only when every one is seen.
//
// Most of them are questions about exchanges and chains (pktexchange.go, pktchain.go),
// which are built by other code. So the evaluation is a list of checkers, asked in order:
// the first one that can answer a line answers it. The packet checker below is the last
// in the list and answers what packets, streams and the action's own record can tell —
// a login's outcome from MySQL's OK and ERR packets or the client's exit status, round
// trips as request turns on the connections between two hosts, resets, the password
// seen in a tap's bytes. Where its answer is an approximation of what a chain would say,
// the result says so. A chain checker registers itself in front of it:
//
//	func init() { pktExpectCheckers = append([]pktExpectChecker{pktChainChecker{}}, pktExpectCheckers...) }

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// pktExpect is one expectation line.
type pktExpect struct {
	// Chain names the operation the line is about: login, statement, commit, write-set,
	// failover, election, routed, redirect, sync. Exchange names one exchange instead, by
	// protocol, operation and fields matched as globs ({proto: ldap, op: bind, dn: "uid=*"}).
	Chain    string            `json:"chain,omitempty"`
	Exchange map[string]string `json:"exchange,omitempty"`
	// What is expected of it: an outcome (ok | error), a result code, a number of round
	// trips between two path roles, a duration, a count of matching exchanges, or that it
	// is not seen at all (seen: false).
	Outcome    string          `json:"outcome,omitempty"`
	Result     *pktExpectValue `json:"result,omitempty"`
	RoundTrips *pktExpectBound `json:"roundTrips,omitempty"`
	DurationMs *pktExpectBound `json:"durationMs,omitempty"`
	Count      *pktExpectBound `json:"count,omitempty"`
	Seen       *bool           `json:"seen,omitempty"`
	// Capture-wide lines.
	NoReset  bool   `json:"noReset,omitempty"`
	NoSecret bool   `json:"noSecret,omitempty"`
	Text     string `json:"text,omitempty"` // a message whose summary holds this text
	// Note says what the line means, for the report.
	Note string `json:"note,omitempty"`
}

// pktExpectValue is a result code written as a number (LDAP 0, MySQL 1045) or a name
// (NotWritablePrimary, MOVED, 28P01).
type pktExpectValue string

func (v *pktExpectValue) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*v = pktExpectValue(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("a result is a number or a name")
	}
	*v = pktExpectValue(n.String())
	return nil
}

// pktExpectBound is a range, and for round trips the two path roles they are counted
// between.
type pktExpectBound struct {
	Between []string `json:"between,omitempty"`
	AtMost  *float64 `json:"atMost,omitempty"`
	AtLeast *float64 `json:"atLeast,omitempty"`
}

func (b *pktExpectBound) holds(v float64) bool {
	return (b.AtMost == nil || v <= *b.AtMost) && (b.AtLeast == nil || v >= *b.AtLeast)
}

func (b *pktExpectBound) String() string {
	switch {
	case b.AtMost != nil && b.AtLeast != nil:
		return fmt.Sprintf("between %s and %s", pktExpectNum(*b.AtLeast), pktExpectNum(*b.AtMost))
	case b.AtMost != nil:
		return "at most " + pktExpectNum(*b.AtMost)
	case b.AtLeast != nil:
		return "at least " + pktExpectNum(*b.AtLeast)
	}
	return "any"
}

func pktExpectNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// pktExpectResult is one line, expected against seen.
type pktExpectResult struct {
	Expect string `json:"expect"`
	Seen   string `json:"seen"`
	// State is pass, fail, or unknown when no checker could tell (a chain the decoders do
	// not build yet). Unknown counts as not seen for the exit status.
	State string `json:"state"`
	// By is which checker answered; Approximate marks an answer made from packets where a
	// chain would say it exactly.
	By          string `json:"by,omitempty"`
	Approximate bool   `json:"approximate,omitempty"`
	Note        string `json:"note,omitempty"`
}

// pktExpectEnv is what a checker reads: the merged decode, the taps, the path roles
// with their addresses, and the action's record.
type pktExpectEnv struct {
	Decoded *pktDecoded
	Taps    []*pktTap
	Hosts   []pktHost
	Action  *pktActionResult
	// Roles maps a path role (client, server, directory…) to its addresses. "database"
	// is a synonym of server, as recipes write it.
	Roles map[string][]string
	// Capture is the capture itself, for checkers that keep their own derived data on it
	// (chains). Read only.
	Capture *pktCapture

	model *pktModel // built on first use by pktChainChecker
}

// pktExpectChecker answers expectation lines it understands; ok false passes the line
// to the next checker.
type pktExpectChecker interface {
	Name() string
	Check(env *pktExpectEnv, e pktExpect) (res pktExpectResult, ok bool)
}

// pktExpectCheckers is asked in order; the packet checker is the fallback.
var pktExpectCheckers = []pktExpectChecker{pktPacketChecker{}}

// pktDescribeExpect is the line as the report prints it.
func pktDescribeExpect(e pktExpect) string {
	var subj string
	switch {
	case e.Chain != "":
		subj = e.Chain
	case len(e.Exchange) > 0:
		keys := pktSortedKeys(e.Exchange)
		var parts []string
		for _, k := range keys {
			parts = append(parts, k+"="+e.Exchange[k])
		}
		subj = "exchange " + strings.Join(parts, " ")
	case e.NoReset:
		return "no connection ends with a reset"
	case e.NoSecret:
		return "the password is not seen in the clear at any tap"
	case e.Text != "":
		subj = fmt.Sprintf("a message with %q", e.Text)
	default:
		subj = "capture"
	}
	var what []string
	if e.Seen != nil && !*e.Seen {
		what = append(what, "not seen")
	}
	if e.Outcome != "" {
		what = append(what, "outcome "+e.Outcome)
	}
	if e.Result != nil {
		what = append(what, "result "+string(*e.Result))
	}
	if e.RoundTrips != nil {
		s := "round trips " + e.RoundTrips.String()
		if len(e.RoundTrips.Between) == 2 {
			s += " between " + e.RoundTrips.Between[0] + " and " + e.RoundTrips.Between[1]
		}
		what = append(what, s)
	}
	if e.DurationMs != nil {
		what = append(what, "duration "+e.DurationMs.String()+" ms")
	}
	if e.Count != nil {
		what = append(what, "count "+e.Count.String())
	}
	if len(what) == 0 {
		what = append(what, "seen")
	}
	return subj + ": " + strings.Join(what, ", ")
}

// pktValidateExpect checks a line's shape, for recipes and requests.
func pktValidateExpect(e pktExpect) error {
	n := 0
	for _, b := range []bool{e.Chain != "", len(e.Exchange) > 0, e.NoReset, e.NoSecret, e.Text != ""} {
		if b {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("an expectation is about one thing: a chain, an exchange, noReset, noSecret or text")
	}
	if len(e.Exchange) > 0 && e.Exchange["proto"] == "" {
		return fmt.Errorf("an exchange expectation names its proto")
	}
	switch e.Outcome {
	case "", "ok", "error", "any":
	default:
		return fmt.Errorf("outcome is ok, error or any")
	}
	if e.RoundTrips != nil && len(e.RoundTrips.Between) != 0 && len(e.RoundTrips.Between) != 2 {
		return fmt.Errorf("roundTrips.between names two path roles")
	}
	for _, b := range []*pktExpectBound{e.RoundTrips, e.DurationMs, e.Count} {
		if b != nil && b.AtMost == nil && b.AtLeast == nil {
			return fmt.Errorf("a bound needs atMost or atLeast")
		}
	}
	return nil
}

// pktCheckExpect evaluates every line against a finished capture.
func pktCheckExpect(c *pktCapture, expects []pktExpect) []pktExpectResult {
	env := pktExpectEnvOf(c)
	out := make([]pktExpectResult, 0, len(expects))
	for _, e := range expects {
		desc := pktDescribeExpect(e)
		var res pktExpectResult
		answered := false
		if env.Decoded == nil {
			res, answered = pktExpectResult{Seen: "the capture has no decode", State: "unknown"}, true
		}
		why := ""
		for _, ch := range pktExpectCheckers {
			if answered {
				break
			}
			r, ok := ch.Check(env, e)
			if ok {
				res, answered = r, true
				if res.By == "" {
					res.By = ch.Name()
				}
			} else if why == "" {
				why = r.Seen
			}
		}
		if !answered {
			res = pktExpectResult{State: "unknown", Seen: pktOr(why, "no checker can answer this yet: elections, failovers, commits and redirects need the replication and routing link rules, which are not built yet")}
		}
		res.Expect = desc
		if res.Note == "" {
			res.Note = e.Note
		}
		out = append(out, res)
	}
	return out
}

// pktExpectSummary counts passes and lines not seen (failed or unknown).
func pktExpectSummary(rs []pktExpectResult) (pass, fail int) {
	for _, r := range rs {
		if r.State == "pass" {
			pass++
		} else {
			fail++
		}
	}
	return
}

// pktExpectEnvOf takes what the checkers read from a capture, under its lock.
func pktExpectEnvOf(c *pktCapture) *pktExpectEnv {
	c.mu.Lock()
	defer c.mu.Unlock()
	env := &pktExpectEnv{Decoded: c.decoded, Taps: c.Taps, Hosts: c.Hosts, Action: c.Action, Capture: c,
		Roles: map[string][]string{}}
	nodeIPs := map[string][]string{}
	for _, h := range c.Hosts {
		if h.NodeID != "" {
			nodeIPs[fmt.Sprintf("%d/%s", h.StackID, h.NodeID)] = append(nodeIPs[fmt.Sprintf("%d/%s", h.StackID, h.NodeID)], h.IP)
		}
	}
	for _, t := range c.Taps {
		if t.Role == "" {
			continue
		}
		ips := t.Addresses
		if len(ips) == 0 {
			ips = nodeIPs[fmt.Sprintf("%d/%s", t.StackID, t.NodeID)]
		}
		env.Roles[t.Role] = append(env.Roles[t.Role], ips...)
	}
	if s, ok := env.Roles[pktPathServer]; ok {
		env.Roles["database"] = s
	}
	return env
}

// ---------------------------------------------------------------- the packet checker

type pktPacketChecker struct{}

func (pktPacketChecker) Name() string { return "packets" }

func pktIPOf(addr string) string {
	if i := strings.LastIndexByte(addr, ':'); i >= 0 {
		return addr[:i]
	}
	return addr
}

func pktIn(ip string, set []string) bool {
	for _, s := range set {
		if s == ip {
			return true
		}
	}
	return false
}

func (pktPacketChecker) Check(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	d := env.Decoded
	switch {
	case e.NoReset:
		// Inside the action's window when there is one: a reset of an earlier connection
		// is not the operation's.
		win := pktActionWindow(env.Action)
		var reset []string
		for _, s := range d.Streams {
			if win[0] > 0 && (s.EndTS < win[0]-1 || s.StartTS > win[1]+1) {
				continue
			}
			if s.Reset {
				reset = append(reset, pktHostName(env, s.Client)+" → "+pktHostName(env, s.Server))
			}
		}
		if len(reset) == 0 {
			return pktExpectResult{State: "pass", Seen: fmt.Sprintf("no reset in %d connections", len(d.Streams))}, true
		}
		return pktExpectResult{State: "fail", Seen: fmt.Sprintf("%d connections reset: %s", len(reset), strings.Join(pktFirstN(reset, 4), "; "))}, true

	case e.NoSecret:
		a := env.Action
		if a == nil || !a.SecretChecked {
			return pktExpectResult{State: "unknown", Seen: "no password was given to the action, so none could be looked for"}, true
		}
		if len(a.SecretSeenAt) == 0 {
			return pktExpectResult{State: "pass", Seen: "the password is in no tap's bytes"}, true
		}
		return pktExpectResult{State: "fail", Seen: "the password crossed the wire in the clear, seen at " + strings.Join(a.SecretSeenAt, ", ")}, true

	case e.Text != "":
		n := 0
		needle := strings.ToLower(e.Text)
		for i := range d.Packets {
			if strings.Contains(strings.ToLower(d.Packets[i].Info), needle) {
				n++
			}
		}
		want := e.Seen == nil || *e.Seen
		seen := fmt.Sprintf("%d messages hold %q", n, e.Text)
		if e.Count != nil {
			return pktExpectResult{State: pktPassFail(e.Count.holds(float64(n))), Seen: seen}, true
		}
		return pktExpectResult{State: pktPassFail((n > 0) == want), Seen: seen}, true

	case len(e.Exchange) > 0:
		return pktCheckExchangeByPackets(env, e)

	case e.Chain != "":
		return pktCheckChainByPackets(env, e)
	}
	return pktExpectResult{}, false
}

func pktPassFail(ok bool) string {
	if ok {
		return "pass"
	}
	return "fail"
}

func pktFirstN(ss []string, n int) []string {
	if len(ss) > n {
		return append(ss[:n:n], fmt.Sprintf("and %d more", len(ss)-n))
	}
	return ss
}

// pktHostName names an address by its node when the capture knows it.
func pktHostName(env *pktExpectEnv, addr string) string {
	ip := pktIPOf(addr)
	for _, h := range env.Hosts {
		if h.IP == ip && h.Name != "" {
			return h.Name
		}
	}
	return ip
}

// pktCheckExchangeByPackets matches response rows of the protocol whose summary names the
// operation and every other field's value; the result is compared with the row's error
// code, SQLSTATE or status. Without a decoder for the protocol it cannot answer.
func pktCheckExchangeByPackets(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	proto := strings.ToLower(e.Exchange["proto"])
	op := strings.ToLower(e.Exchange["op"])
	var matched []pktPacket
	any := false
	for i, p := range env.Decoded.Packets {
		if strings.ToLower(p.Proto) != proto {
			continue
		}
		any = true
		info := strings.ToLower(p.Info)
		if op != "" && !strings.Contains(info, op) {
			continue
		}
		ok := true
		for k, v := range e.Exchange {
			if k == "proto" || k == "op" {
				continue
			}
			if !pktGlobIn(strings.ToLower(v), info) {
				ok = false
				break
			}
		}
		if ok {
			// A request names what was asked (an LDAP bind's DN); its answer carries the
			// result. Pair the two, so the result is read from the answer.
			if r, found := pktAnswerOf(env.Decoded.Packets, i); found {
				matched = append(matched, r)
			} else {
				matched = append(matched, p)
			}
		}
	}
	if !any {
		return pktExpectResult{State: "unknown", Seen: "no " + e.Exchange["proto"] + " messages were decoded; the exchange checker answers this"}, false
	}
	want := e.Seen == nil || *e.Seen
	if e.Count != nil {
		return pktExpectResult{State: pktPassFail(e.Count.holds(float64(len(matched)))), Seen: fmt.Sprintf("%d matching messages", len(matched)), Approximate: true}, true
	}
	if !want {
		return pktExpectResult{State: pktPassFail(len(matched) == 0), Seen: fmt.Sprintf("%d matching messages", len(matched)), Approximate: true}, true
	}
	if len(matched) == 0 {
		return pktExpectResult{State: "fail", Seen: "no matching message", Approximate: true}, true
	}
	if e.Result == nil && e.Outcome == "" {
		return pktExpectResult{State: "pass", Seen: fmt.Sprintf("%d matching messages, first: %s", len(matched), matched[0].Info), Approximate: true}, true
	}
	for _, p := range matched {
		if p.Dir == "c2s" {
			continue
		}
		code := pktResultOf(p)
		if e.Result != nil && code == string(*e.Result) {
			return pktExpectResult{State: "pass", Seen: "result " + code + ": " + p.Info, Approximate: true}, true
		}
		if e.Result == nil && e.Outcome != "" && (e.Outcome == "any" || (e.Outcome == "ok") == (code == "0")) {
			return pktExpectResult{State: "pass", Seen: p.Info, Approximate: true}, true
		}
	}
	return pktExpectResult{State: "fail", Seen: "matching messages, none with that result: " + matched[len(matched)-1].Info, Approximate: true}, true
}

// pktResultOf is a response row's result as a code: the MySQL error number, the
// SQLSTATE, the first word of an error status, or 0 for a success.
func pktResultOf(p pktPacket) string {
	switch {
	case p.ErrCode != 0:
		return strconv.Itoa(p.ErrCode)
	case p.ErrState != "":
		return p.ErrState
	case strings.HasPrefix(p.Status, "Error"):
		f := strings.Fields(p.Status)
		if len(f) > 1 {
			return strings.Trim(f[1], ":")
		}
		return "error"
	}
	if strings.Contains(strings.ToLower(p.Info), "result ") {
		f := strings.Fields(p.Info[strings.Index(strings.ToLower(p.Info), "result ")+7:])
		if len(f) > 0 {
			return strings.Trim(f[0], ",;:()")
		}
	}
	return "0"
}

// pktGlobIn reports whether the glob matches some word of the text, or the text holds
// it outright (no wildcards).
func pktGlobIn(glob, text string) bool {
	if !strings.ContainsAny(glob, "*?[") {
		return strings.Contains(text, glob)
	}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '"' || r == ',' || r == '(' || r == ')' }) {
		if ok, _ := path.Match(glob, w); ok {
			return true
		}
	}
	return false
}

// pktCheckChainByPackets answers the chain lines packets can: a login's or a
// statement's outcome and duration, and the round trips between two path roles. Other
// chains (an election, a failover) need pktchain.go.
func pktCheckChainByPackets(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	if e.RoundTrips != nil && len(e.RoundTrips.Between) == 2 {
		a, b := pktRoleAddrs(env, e.RoundTrips.Between[0]), pktRoleAddrs(env, e.RoundTrips.Between[1])
		if len(a) == 0 || len(b) == 0 {
			return pktExpectResult{State: "unknown", Seen: fmt.Sprintf("the capture has no tap in the role %s or %s", e.RoundTrips.Between[0], e.RoundTrips.Between[1])}, true
		}
		n := pktCountRoundTrips(env.Decoded, a, b, pktActionWindow(env.Action))
		return pktExpectResult{State: pktPassFail(e.RoundTrips.holds(float64(n))), Approximate: true,
			Seen: fmt.Sprintf("%d round trips between %s and %s (a connection's handshake and each request answered)", n, e.RoundTrips.Between[0], e.RoundTrips.Between[1])}, true
	}
	switch e.Chain {
	case "login", "statement", "commit", "command", "write":
	default:
		return pktExpectResult{}, false
	}
	a := env.Action
	if e.DurationMs != nil {
		ms, how := pktChainDuration(env)
		if ms < 0 {
			return pktExpectResult{State: "unknown", Seen: "no connection from the client to the server in the capture"}, true
		}
		return pktExpectResult{State: pktPassFail(e.DurationMs.holds(ms)), Approximate: true,
			Seen: fmt.Sprintf("%.1f ms (%s)", ms, how)}, true
	}
	if e.Outcome == "" && e.Result == nil {
		return pktExpectResult{}, false
	}
	// The wire first: MySQL says OK or ERR to a login in the clear, PostgreSQL says
	// AuthenticationOk or an ErrorResponse; under TLS neither is readable.
	wire, wireCode := "", ""
	if e.Chain == "login" {
		wire, wireCode = pktLoginOnWire(env)
	}
	if wire == "" && a != nil && a.State != "waiting" && a.State != "running" {
		switch {
		case a.State == "done":
			wire, wireCode = "ok", "0"
		case a.State == "failed":
			wire, wireCode = "error", strconv.Itoa(a.Exit)
		}
		if wire != "" {
			seen := fmt.Sprintf("the client exited %d", a.Exit)
			if a.Output != "" {
				seen += ": " + pktFirstLine(a.Output)
			}
			return pktChainVerdict(e, wire, wireCode, seen, true), true
		}
	}
	if wire == "" {
		return pktExpectResult{State: "unknown", Seen: "neither the wire (encrypted or absent) nor an action tells the outcome"}, true
	}
	return pktChainVerdict(e, wire, wireCode, "on the wire: "+wire+" "+wireCode, false), true
}

func pktChainVerdict(e pktExpect, outcome, code, seen string, approx bool) pktExpectResult {
	ok := e.Outcome == "" || e.Outcome == "any" || e.Outcome == outcome
	if e.Result != nil {
		ok = ok && string(*e.Result) == code
	}
	return pktExpectResult{State: pktPassFail(ok), Seen: seen, Approximate: approx}
}

func pktFirstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// pktLoginOnWire is the last login answer on a connection from the client to the server:
// ok, or error with its code; "" when none is readable.
func pktLoginOnWire(env *pktExpectEnv) (string, string) {
	clients, servers := pktRoleAddrs(env, pktPathClient), pktRoleAddrs(env, pktPathServer)
	if fr := pktRoleAddrs(env, pktPathProxy); len(fr) > 0 {
		servers = fr
	}
	win := pktActionWindow(env.Action)
	outcome, code := "", ""
	for _, p := range env.Decoded.Packets {
		if p.Dir != "s2c" || (len(clients) > 0 && !pktIn(pktIPOf(p.Dst), clients)) || (len(servers) > 0 && !pktIn(pktIPOf(p.Src), servers)) {
			continue
		}
		if win[0] > 0 && (p.TSUnix < win[0]-1 || p.TSUnix > win[1]+1) {
			continue
		}
		switch {
		case strings.HasPrefix(p.Info, "Login OK"), strings.HasPrefix(p.Info, "AuthenticationOk"):
			outcome, code = "ok", "0"
		case p.Proto == "MySQL" && p.ErrCode != 0 && outcome == "":
			outcome, code = "error", strconv.Itoa(p.ErrCode)
		case p.Proto == "PostgreSQL" && strings.HasPrefix(p.ErrState, "28") && outcome == "":
			outcome, code = "error", p.ErrState
		}
	}
	return outcome, code
}

// pktActionWindow is the action's start and end, or zeros.
func pktActionWindow(a *pktActionResult) [2]float64 {
	if a == nil || a.StartedAt == 0 {
		return [2]float64{}
	}
	end := a.EndedAt
	if end == 0 {
		end = a.StartedAt + 3600
	}
	return [2]float64{a.StartedAt, end}
}

// pktRoleAddrs is the addresses of a path role.
func pktRoleAddrs(env *pktExpectEnv, role string) []string {
	return env.Roles[strings.ToLower(role)]
}

// pktRoundTrips counts, on the connections between a and b (inside the action's window
// when there is one), each TCP handshake and each turn from a request to its answer, and
// each DNS query answered between them.
func pktCountRoundTrips(d *pktDecoded, a, b []string, win [2]float64) int {
	between := func(src, dst string) bool {
		s, t := pktIPOf(src), pktIPOf(dst)
		return (pktIn(s, a) && pktIn(t, b)) || (pktIn(s, b) && pktIn(t, a))
	}
	n := 0
	last := map[int]string{}
	for _, p := range d.Packets {
		if win[0] > 0 && (p.TSUnix < win[0]-1 || p.TSUnix > win[1]+1) {
			continue
		}
		if !between(p.Src, p.Dst) {
			continue
		}
		if p.Proto == "DNS" {
			if strings.HasPrefix(p.Info, "DNS response") {
				n++
			}
			continue
		}
		if p.Dir == "" {
			continue
		}
		if strings.Contains(p.Flags, "S") && !strings.Contains(p.Flags, "A") {
			n++
			continue
		}
		if p.PayloadLen == 0 {
			continue
		}
		if p.Dir == "s2c" && last[p.Stream] == "c2s" {
			n++
		}
		last[p.Stream] = p.Dir
	}
	return n
}

// pktChainDuration is the time of the client's last connection to the front of the path
// that started inside the action's window: from its SYN (or first frame) to its last.
func pktChainDuration(env *pktExpectEnv) (float64, string) {
	clients, servers := pktRoleAddrs(env, pktPathClient), pktRoleAddrs(env, pktPathServer)
	if fr := pktRoleAddrs(env, pktPathProxy); len(fr) > 0 {
		servers = fr
	}
	win := pktActionWindow(env.Action)
	var cands []pktStream
	for _, s := range env.Decoded.Streams {
		if len(clients) > 0 && !pktIn(pktIPOf(s.Client), clients) {
			continue
		}
		if len(servers) > 0 && !pktIn(pktIPOf(s.Server), servers) {
			continue
		}
		if win[0] > 0 && (s.StartTS < win[0]-1 || s.StartTS > win[1]+1) {
			continue
		}
		cands = append(cands, s)
	}
	if len(cands) == 0 {
		return -1, ""
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].StartTS < cands[j].StartTS })
	s := cands[len(cands)-1]
	return (s.EndTS - s.StartTS) * 1000, fmt.Sprintf("the connection %s → %s, first frame to last", pktHostName(env, s.Client), pktHostName(env, s.Server))
}

// pktExpectReport is the answer of /captures/{id}/expect.
type pktExpectReport struct {
	Capture string            `json:"capture"`
	Recipe  string            `json:"recipe,omitempty"`
	Results []pktExpectResult `json:"results"`
	Pass    int               `json:"pass"`
	Fail    int               `json:"fail"`
}

// handlePktExpect evaluates expectations on a finished capture: the lines of its recipe
// (GET), or the lines given (POST {expect: […]}).
func (a *App) handlePktExpect(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	c.mu.Lock()
	state, recipe := c.State, c.Recipe
	c.mu.Unlock()
	if state != "ready" {
		writeErr(w, http.StatusConflict, "the capture is "+state+": expectations are checked once it is decoded")
		return
	}
	var lines []pktExpect
	if r.Method == http.MethodPost {
		var body struct {
			Expect []pktExpect `json:"expect"`
		}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
		for i, e := range body.Expect {
			if err := pktValidateExpect(e); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("expect[%d]: %v", i, err))
				return
			}
		}
		lines = body.Expect
	} else {
		if recipe == "" {
			writeErr(w, http.StatusNotFound, "the capture follows no recipe: POST the expectations to check")
			return
		}
		rc, err := pktLoadRecipe(recipe)
		if err != nil {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		lines = pktExpandExpect(rc.Expect, c.Action)
	}
	res := pktCheckExpect(c, lines)
	pass, fail := pktExpectSummary(res)
	writeJSON(w, http.StatusOK, pktExpectReport{Capture: c.ID, Recipe: recipe, Results: res, Pass: pass, Fail: fail})
}

// pktRequestID reads "<op>Request(<id>)" at the start of a row's summary, as the LDAP
// decoder writes it.
var pktRequestID = regexp.MustCompile(`^([a-z]+)Request\((\d+)\)`)

// pktAnswerOf finds the answer to the request at row i: the next row of the same stream
// from the server whose summary is "<op>Response(<id>)", or "searchResDone(<id>)" for a
// search. Rows that are not "<op>Request(<id>)" have no answer here.
func pktAnswerOf(rows []pktPacket, i int) (pktPacket, bool) {
	m := pktRequestID.FindStringSubmatch(rows[i].Info)
	if m == nil {
		return pktPacket{}, false
	}
	want := []string{m[1] + "Response(" + m[2] + ")"}
	if m[1] == "search" {
		want = append(want, "searchResDone("+m[2]+")")
	}
	for _, r := range rows[i+1:] {
		if r.Stream != rows[i].Stream || r.Proto != rows[i].Proto {
			continue
		}
		for _, w := range want {
			if strings.HasPrefix(r.Info, w) {
				return r, true
			}
		}
	}
	return pktPacket{}, false
}

// pktExpandExpect fills a recipe's placeholders from the action that ran: {{user}} is the
// account it logged in as, so "uid={{user}}*" follows --user rather than the recipe's
// default; without one it matches any user.
func pktExpandExpect(lines []pktExpect, a *pktActionResult) []pktExpect {
	user := "*" // no action, or none that logged in: any user
	if a != nil && a.User != "" {
		user = a.User
	}
	out := make([]pktExpect, len(lines))
	for i, e := range lines {
		out[i] = e
		if len(e.Exchange) > 0 {
			m := make(map[string]string, len(e.Exchange))
			for k, v := range e.Exchange {
				m[k] = strings.ReplaceAll(v, "{{user}}", user)
			}
			out[i].Exchange = m
		}
		out[i].Text = strings.ReplaceAll(e.Text, "{{user}}", user)
	}
	return out
}
