package main

import (
	"strings"
	"sync"
	"testing"
)

// pktLabCapture is the lab run as a finished three-tap capture with path roles.
func pktLabCapture(t *testing.T, prefix string) *pktCapture {
	t.Helper()
	taps := pktLabTaps(t, prefix, "node")
	roles := []string{pktPathClient, pktPathServer, pktPathDirectory}
	for i, tp := range taps {
		tp.Role, tp.State = roles[i], "ready"
	}
	hosts := map[string]pktHost{
		"10.112.1.2": {IP: "10.112.1.2", Name: "intranet-01"},
		"10.112.1.3": {IP: "10.112.1.3", Name: "ps-01"},
		"10.112.1.4": {IP: "10.112.1.4", Name: "ps-02"},
	}
	c := &pktCapture{ID: "lab", Source: "node", State: "ready", Taps: taps, mu: &sync.Mutex{}}
	c.decoded = pktMerge(taps, hosts)
	c.Hosts = pktHostsSeen(c.decoded, hosts, taps)
	return c
}

func pktBound(most, least float64) *pktExpectBound {
	b := &pktExpectBound{}
	if most >= 0 {
		b.AtMost = &most
	}
	if least >= 0 {
		b.AtLeast = &least
	}
	return b
}

func TestPktExpectOnTheLabLogin(t *testing.T) {
	c := pktLabCapture(t, "login")
	// The last login of the run is the LDAP one without TLS (stream 9): the action
	// window that a capture with an action would have.
	var login pktStream
	for _, s := range c.decoded.Streams {
		if s.User == "testuser01" {
			login = s
		}
	}
	c.Action = &pktActionResult{Kind: pktActLogin, State: "done", StartedAt: login.StartTS - 0.01, EndedAt: login.EndTS + 0.01,
		PasswordGiven: true, SecretChecked: true, SecretSeenAt: []string{"ps-01", "intranet-01"}}
	no := false
	ok0 := pktExpectValue("0")
	lines := []pktExpect{
		{Chain: "login", Outcome: "ok"},
		{Chain: "login", RoundTrips: &pktExpectBound{Between: []string{"database", "directory"}, AtMost: pktBound(8, -1).AtMost}},
		{Chain: "login", DurationMs: pktBound(50, -1)},
		{Text: "Login OK"},
		{Text: "Access denied", Seen: &no},
		{NoReset: true},
		{NoSecret: true},
		{Exchange: map[string]string{"proto": "ldap", "op": "bind", "dn": "uid=testuser01*"}, Result: &ok0},
		{Chain: "election", Outcome: "ok"},
	}
	res := pktCheckExpect(c, lines)
	for i, r := range res {
		t.Logf("%-70s %-7s %s", r.Expect, r.State, r.Seen)
		_ = i
	}
	want := []string{"pass", "pass", "pass", "pass", "pass", "pass", "fail", "pass", "unknown"}
	for i, w := range want {
		if res[i].State != w {
			t.Errorf("%s: %s (%s), want %s", res[i].Expect, res[i].State, res[i].Seen, w)
		}
	}
	if !strings.Contains(res[0].Seen, "ok in") || res[0].Approximate {
		t.Errorf("the login's outcome comes from its auth exchange: %+v", res[0])
	}
	// The bind request names the DN; its answer, paired by message id, carries the result.
	if !strings.Contains(res[7].Seen, "result 0") || res[7].By != "chains" {
		t.Errorf("the bind's result comes from its answer: %s", res[7].Seen)
	}
	c.Action = nil
	if r := pktCheckExpect(c, []pktExpect{{NoReset: true}}); r[0].State != "fail" {
		t.Errorf("without an action, an earlier login's reset counts: %+v", r[0])
	}
	if !strings.Contains(res[6].Seen, "intranet-01") {
		t.Errorf("secret: %s", res[6].Seen)
	}
	if p, f := pktExpectSummary(res); p != 7 || f != 2 {
		t.Errorf("summary %d/%d", p, f)
	}
}

func TestPktExpectSlowLoginRoundTrips(t *testing.T) {
	fast, slow := pktLabCapture(t, "login"), pktLabCapture(t, "slow")
	count := func(c *pktCapture) (int, float64) {
		var login pktStream
		for _, s := range c.decoded.Streams {
			if s.User == "testuser01" {
				login = s
			}
		}
		if login.User == "" {
			t.Skip("no LDAP login in the capture")
		}
		win := [2]float64{login.StartTS, login.EndTS}
		return pktCountRoundTrips(c.decoded, []string{"10.112.1.3"}, []string{"10.112.1.2"}, win), (login.EndTS - login.StartTS) * 1000
	}
	nf, df := count(fast)
	ns, ds := count(slow)
	t.Logf("fast: %d round trips, %.1f ms; slow: %d round trips, %.1f ms", nf, df, ns, ds)
	if nf != ns || nf == 0 {
		t.Errorf("the delay changes the time, not the round trips: %d against %d", nf, ns)
	}
	if ds < df+float64(nf-2)*200 {
		t.Errorf("200 ms per round trip to the directory should show: %.1f against %.1f ms", ds, df)
	}
}

func TestPktExpectFromTheActionAlone(t *testing.T) {
	c := &pktCapture{ID: "x", State: "ready", mu: &sync.Mutex{}, decoded: &pktDecoded{},
		Action: &pktActionResult{Kind: pktActLogin, State: "failed", Exit: 1, Output: "ERROR 1045 (28000): Access denied", StartedAt: 1, EndedAt: 2}}
	code := pktExpectValue("1")
	res := pktCheckExpect(c, []pktExpect{{Chain: "login", Outcome: "ok"}, {Chain: "login", Outcome: "error", Result: &code}, {NoSecret: true}})
	if res[0].State != "fail" || !res[0].Approximate || !strings.Contains(res[0].Seen, "Access denied") {
		t.Errorf("%+v", res[0])
	}
	if res[1].State != "pass" {
		t.Errorf("%+v", res[1])
	}
	if res[2].State != "unknown" {
		t.Errorf("no password, no secret check: %+v", res[2])
	}
	if d := pktDescribeExpect(pktExpect{Chain: "login", RoundTrips: &pktExpectBound{Between: []string{"database", "directory"}, AtMost: pktBound(8, -1).AtMost}}); d != "login: round trips at most 8 between database and directory" {
		t.Errorf("describe %q", d)
	}
}

// A chain checker registered in front answers before the packet checker.
type pktFakeChainChecker struct{}

func (pktFakeChainChecker) Name() string { return "chains" }
func (pktFakeChainChecker) Check(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	if e.Chain == "election" {
		return pktExpectResult{State: "pass", Seen: "pxc-2 became primary"}, true
	}
	return pktExpectResult{}, false
}

func TestPktExpectCheckerOrder(t *testing.T) {
	saved := pktExpectCheckers
	defer func() { pktExpectCheckers = saved }()
	pktExpectCheckers = append([]pktExpectChecker{pktFakeChainChecker{}}, pktExpectCheckers...)
	c := &pktCapture{ID: "x", State: "ready", mu: &sync.Mutex{}, decoded: &pktDecoded{}}
	res := pktCheckExpect(c, []pktExpect{{Chain: "election", Outcome: "ok"}, {NoReset: true}})
	if res[0].State != "pass" || res[0].By != "chains" || res[1].By != "packets" {
		t.Errorf("%+v", res)
	}
}

func TestPktExpandExpectUser(t *testing.T) {
	lines := []pktExpect{{Exchange: map[string]string{"proto": "ldap", "dn": "uid={{user}}*"}}}
	if got := pktExpandExpect(lines, &pktActionResult{User: "pktuser"}); got[0].Exchange["dn"] != "uid=pktuser*" {
		t.Errorf("with an action: %v", got[0].Exchange)
	}
	if got := pktExpandExpect(lines, nil); got[0].Exchange["dn"] != "uid=**" {
		t.Errorf("without one: %v", got[0].Exchange)
	}
	if lines[0].Exchange["dn"] != "uid={{user}}*" {
		t.Errorf("the recipe's own lines were changed")
	}
}
