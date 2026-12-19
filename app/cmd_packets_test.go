package main

import (
	"errors"
	"strings"
	"testing"
)

func TestPacketsRunArguments(t *testing.T) {
	o, err := pktCLIParseRun([]string{"directory-login", "--stack", "lab", "--from", "ps-02", "--to", "ps-01",
		"--user", "testuser01", "--password", "pw", "--include", "directory, dns", "--seconds", "40", "--quiet"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Recipe != "directory-login" || o.Stack != "lab" || o.From != "ps-02" || o.To != "ps-01" || o.User != "testuser01" ||
		o.Password != "pw" || strings.Join(o.Include, "|") != "directory|dns" || o.Seconds != 40 || !o.Quiet || o.TLS {
		t.Fatalf("%+v", o)
	}
	var usage errUsage
	if _, err := pktCLIParseRun([]string{"directory-login", "--stack", "lab"}); !errors.As(err, &usage) {
		t.Errorf("missing --from/--to: %v", err)
	}
	if _, err := pktCLIParseRun([]string{"--stack", "lab", "--from", "a", "--to", "b"}); !errors.As(err, &usage) {
		t.Errorf("missing NAME: %v", err)
	}
	if _, err := pktCLIParseRun([]string{"x", "--stack", "s", "--from", "a", "--to", "b", "--seconds", "9999"}); !errors.As(err, &usage) {
		t.Errorf("seconds: %v", err)
	}
	if p, _ := pktCLIReadPassword("plain"); p != "plain" {
		t.Errorf("password %q", p)
	}
}

func pktTestPlan() pktPathPlan {
	return pktPathPlan{StackID: 3, Taps: []pktPathTap{
		{StackID: 3, NodeID: "c", Label: "ps-02", Role: "client", Filter: "f1", Running: true},
		{StackID: 3, NodeID: "x", Label: "proxysql-1", Role: "proxy", Engine: "mysql", Filter: "f2", Running: true},
		{StackID: 3, NodeID: "s", Label: "ps-01", Role: "server", Engine: "mysql", Filter: "f3", Running: true},
		{StackID: 3, NodeID: "i", Label: "intranet-01", Role: "directory", AlsoRoles: []string{"dns"}, Filter: "f4", Running: true},
		{StackID: 3, NodeID: "m", Label: "ps-03", Role: "member", Engine: "mysql", Filter: "f5", Running: false},
	}}
}

func TestPacketsRunBuildsTheCapture(t *testing.T) {
	o := pktCLIRunOpts{From: "ps-02", To: "ps-01", User: "testuser01", Password: "pw"}
	rc, _ := pktLoadRecipe("directory-login")
	body, warnings, err := pktCLIBuildStart(rc, pktTestPlan(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(body.Taps) != 4 || len(warnings) != 1 || !strings.Contains(warnings[0], "ps-03") {
		t.Fatalf("taps %+v warnings %v", body.Taps, warnings)
	}
	if body.Taps[3].PathFilter != "f4" || body.Taps[3].Role != "directory" || body.Recipe != "directory-login" || body.Seconds != 30 {
		t.Errorf("%+v", body)
	}
	a := body.Action
	// Without a target in the recipe the client connects to the front of the path: here
	// the proxy.
	if a == nil || a.Kind != "login" || a.Node.NodeID != "c" || a.Target.NodeID != "x" || a.User != "testuser01" ||
		a.Password != "pw" || a.Auth != "ldap" || a.Engine != "mysql" || a.StopAfterMs != 1500 {
		t.Fatalf("action %+v", a)
	}

	// A recipe whose design requirement is missing says so before anything starts.
	rc, _ = pktLoadRecipe("kerberos-login")
	if _, _, err := pktCLIBuildStart(rc, pktTestPlan(), o); err == nil || !strings.Contains(err.Error(), "kdc") {
		t.Errorf("kerberos without a KDC: %v", err)
	}
	// A recipe for other engines.
	rc, _ = pktLoadRecipe("cluster-redirect")
	plan := pktTestPlan()
	plan.Taps[4].Running = true
	if _, _, err := pktCLIBuildStart(rc, plan, o); err == nil || !strings.Contains(err.Error(), "valkey") {
		t.Errorf("valkey recipe on mysql: %v", err)
	}
	// A recipe that changes the cluster wants the affected node's name.
	rc, _ = pktLoadRecipe("galera-write-set")
	rc.Action.Disruptive, rc.Action.Target = true, "server"
	if _, _, err := pktCLIBuildStart(rc, plan, o); err == nil || !strings.Contains(err.Error(), "--confirm ps-01") {
		t.Errorf("disruptive: %v", err)
	}
	o.Confirm = "ps-01"
	body, _, err = pktCLIBuildStart(rc, plan, o)
	if err != nil || body.Action.Confirm != "ps-01" || body.Action.Target.NodeID != "s" || !strings.Contains(body.Action.Statement, "INSERT") {
		t.Errorf("confirmed: %v %+v", err, body.Action)
	}
	// A command recipe runs where it says.
	rc, _ = pktLoadRecipe("patroni-failover")
	rc.Engines = []string{"mysql"}
	rc.Path.Requires = nil
	body, _, err = pktCLIBuildStart(rc, plan, o)
	if err != nil || body.Action.Node.NodeID != "s" || body.Action.Target != nil || !strings.Contains(body.Action.Command, "kill -STOP") {
		t.Errorf("command: %v %+v", err, body.Action)
	}
}

func TestPacketsReport(t *testing.T) {
	rc, _ := pktLoadRecipe("directory-login")
	c := pktCapture{ID: "abc", Label: "ps-02 · ps-01", Taps: []*pktTap{{Label: "ps-02"}, {Label: "ps-01"}},
		Action: &pktActionResult{Node: "ps-02", Command: "mysql -h ps-01", State: "done", StartedAt: 1, EndedAt: 1.25, Output: "testuser01@%"}}
	rep := pktExpectReport{Pass: 1, Fail: 1, Results: []pktExpectResult{
		{Expect: "login: outcome ok", State: "pass", Seen: "on the wire: ok 0"},
		{Expect: "exchange …", State: "unknown", Seen: "needs chains"}}}
	out := pktCLIReport(rc, c, rep)
	for _, w := range []string{"# Directory login", "after 250 ms", "| testuser01@%", "✓ login: outcome ok", "? exchange", "(1 of 2 seen)"} {
		if !strings.Contains(out, w) {
			t.Errorf("report lacks %q:\n%s", w, out)
		}
	}
}
