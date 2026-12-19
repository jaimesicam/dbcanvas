package main

import (
	"strings"
	"testing"
)

func TestPktRecipesParse(t *testing.T) {
	list, bad := pktRecipes()
	for _, b := range bad {
		t.Errorf("%s: %s", b.File, b.Problem)
	}
	// One per row of the specification's recipe table.
	want := []string{"cluster-failover", "cluster-redirect", "commit-waits-for-replicas", "directory-login",
		"galera-write-set", "kerberos-login", "patroni-failover", "replica-set-election", "replica-sync",
		"replica-transaction", "sharded-read-write", "slow-dependency", "through-a-proxy", "tls-handshake"}
	var got []string
	for _, r := range list {
		got = append(got, r.File)
		if r.Action == nil {
			t.Errorf("%s: no action", r.File)
			continue
		}
		if len(r.Expect) == 0 {
			t.Errorf("%s: no expectations", r.File)
		}
		// A statement for every engine the recipe names.
		if r.Action.Kind == pktActStatement {
			for _, e := range r.Engines {
				if r.Action.statementFor(e) == "" {
					t.Errorf("%s: no statement for %s", r.File, e)
				}
			}
		}
		if r.Action.Disruptive && !strings.Contains(strings.ToLower(r.Note), "pick") && r.Action.Kind == pktActCommand {
			t.Logf("%s: disruptive", r.File)
		}
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("recipes\n got %v\nwant %v", got, want)
	}
	r, err := pktLoadRecipe("directory-login")
	if err != nil || r.Name != "Directory login" || r.Path.Include[0] != "directory" {
		t.Fatalf("%v %+v", err, r)
	}
	if r.Expect[1].Exchange["dn"] != "uid=testuser01*" || r.Expect[1].Result == nil || *r.Expect[1].Result != "0" {
		t.Errorf("the spec's example expectation: %+v", r.Expect[1])
	}
	if r.Expect[2].RoundTrips == nil || *r.Expect[2].RoundTrips.AtMost != 8 || r.Expect[2].RoundTrips.Between[1] != "directory" {
		t.Errorf("round trips: %+v", r.Expect[2])
	}
	if _, err := pktLoadRecipe("Directory login"); err != nil {
		t.Errorf("by display name: %v", err)
	}
	if _, err := pktLoadRecipe("nope"); err == nil {
		t.Errorf("found a recipe that does not exist")
	}
	if r, _ := pktLoadRecipe("commit-waits-for-replicas"); r.Action.databaseFor(pktEngineMongoDB) != "dbcanvas_pkt" || r.Action.databaseFor(pktEngineMySQL) != "" {
		t.Errorf("per-engine database")
	}
}

func TestPktRecipeRejects(t *testing.T) {
	base := "name: x\nnote: y\nengines: [mysql]\npath: {from: client, to: server}\n"
	for _, c := range []struct{ yaml, want string }{
		{"name: x\n", "a name and a note"},
		{base + "colour: blue\n", "unknown field"},
		{strings.Replace(base, "mysql", "oracle", 1), "engine"},
		{strings.Replace(base, "to: server", "to: moon", 1), "roles"},
		{base + "action: {kind: statement}\n", "no statement for mysql"},
		{base + "action: {kind: dance}\n", "action.kind"},
		{base + "expect: [{chain: login, noReset: true}]\n", "about one thing"},
		{base + "expect: [{chain: login, outcome: maybe}]\n", "outcome"},
		{base + "expect: [{chain: login, roundTrips: {between: [a]}}]\n", "two path roles"},
		{"name: x\nnote: y\nengines: [mysql]\npath: {from: client, to: server, include: [moon]}\n", "include"},
		{base + "delay: {role: directory, ms: 5000}\n", "delay"},
	} {
		if _, err := pktParseRecipe("t", []byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.yaml, err, c.want)
		}
	}
}
