package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The account PMM reads a database with keeps the password it was made with: a setting changed after
// the deploy changes neither what a later registration sends nor what the Passwords list shows.
func TestPMMAccountPasswordIsTheRecordedOne(t *testing.T) {
	t.Setenv("PMM_PASSWORD", "made-up-at-deploy")
	recorded := map[string]any{"ps": mysqlFamilySecrets(), "pg": pgFamilySecrets(), "valkey": valkeyFamilySecrets()}
	t.Setenv("PMM_PASSWORD", "made-up-later")

	env := pxcPMMEnv("pmm.example.net", "", "", recorded["ps"].(pxcSecrets), "n1")
	if !slices.Contains(env, "PMM_PW=made-up-at-deploy") {
		t.Error("registering a MySQL server again does not send the password its account was made with")
	}
	if env := pxcPMMEnv("pmm.example.net", "", "", pxcSecrets{}, "n1"); !slices.Contains(env, "PMM_PW=made-up-later") {
		t.Error("a node deployed before the password was recorded does not take the setting's")
	}

	read := func(typ string, secrets any) stackPwAccount {
		t.Helper()
		p := newStackPwNode(designNode{ID: "n", Type: typ}, Deployment{StackID: 1, NodeID: "n", ContainerID: "c0",
			Config: mustJSON(map[string]any{"monitoredBy": "pmm.example.net"}), Secrets: mustJSON(secrets)}, func(string, string) bool { return true })
		for _, x := range stackPwReaders[typ](p) {
			if x.User == "pmm" {
				return x
			}
		}
		t.Fatalf("%s lists no pmm account", typ)
		return stackPwAccount{}
	}
	for typ, sec := range recorded {
		if x := read(typ, sec); x.Password != "made-up-at-deploy" || strings.Contains(x.Use, stackPwFromSettings) {
			t.Errorf("%s: a recorded password is listed as %+v", typ, x)
		}
		var old map[string]any
		json.Unmarshal(mustJSON(sec), &old)
		delete(old, "pmmUserPassword")
		if x := read(typ, old); x.Password != "made-up-later" || !strings.HasSuffix(x.Use, stackPwFromSettings) {
			t.Errorf("%s: a password that was not recorded is listed as %+v", typ, x)
		}
	}
}

// PMM's sample Keycloak users, the same way.
func TestPMMSampleUsersPasswordIsTheRecordedOne(t *testing.T) {
	t.Setenv("KEYCLOAK_USER_PASSWORD", "made-up-later")
	for _, tc := range []struct{ recorded, want, end string }{{"made-up-at-deploy", "made-up-at-deploy", ""}, {"", "made-up-later", stackPwFromSettings}} {
		sec := map[string]any{"adminUser": "admin", "adminPassword": "made-up"}
		if tc.recorded != "" {
			sec["oidcSamplePassword"] = tc.recorded
		}
		p := newStackPwNode(designNode{ID: "n", Type: "pmm"}, Deployment{StackID: 1, NodeID: "n", ContainerID: "c0",
			Config: mustJSON(map[string]any{"oidc": oidcInfo{Enabled: true}}), Secrets: mustJSON(sec)}, func(string, string) bool { return true })
		n := 0
		for _, x := range stackPwPMM(p) {
			if x.User != "alice" && x.User != "bob" {
				continue
			}
			n++
			if x.Password != tc.want || strings.Contains(x.Use, stackPwFromSettings) != (tc.end != "") {
				t.Errorf("recorded %q: listed %+v", tc.recorded, x)
			}
		}
		if n != 2 {
			t.Errorf("recorded %q: %d sample users listed", tc.recorded, n)
		}
	}
}

// Valkey is built with the generated password, whatever an older design still says.
func TestValkeyIgnoresADesignsRootPassword(t *testing.T) {
	t.Setenv("VALKEY_PASSWORD", "made-up-generated")
	var doc designDoc
	if err := json.Unmarshal([]byte(`{"nodes":[{"id":"v","type":"valkey","label":"valkey","rootPassword":"made-up-own"}],
		"frames":[{"id":"f","type":"valkeycluster","label":"vc","rootPassword":"made-up-own"}]}`), &doc); err != nil {
		t.Fatalf("a design that still has rootPassword is refused: %v", err)
	}
	if strings.Contains(string(mustJSON(doc)), "made-up-own") {
		t.Error("the design's own password is still read")
	}
	if got := valkeyFamilySecrets().Password; got != "made-up-generated" {
		t.Errorf("Valkey is built with %q", got)
	}
}
