package main

import (
	"strings"
	"testing"
)

func passwordTestGroups() []stackPwGroup {
	return []stackPwGroup{
		{ID: "f1", Name: "pxc-cluster-01", Nodes: []string{"pxc-01", "pxc-02"}, NodeIDs: []string{"n1", "n2"}, State: stackPwReady, Accounts: []stackPwAccount{
			{User: "admin", Password: "sample-admin-27", Use: "administration"},
			{User: "app", Password: "sample-app-93", Use: "applications"},
			{User: "repl", Password: "sample-repl-16", Use: "replication", Internal: true}}},
		{ID: "n4", Name: "pmm-01", Nodes: []string{"pmm-01"}, NodeIDs: []string{"n4"}, State: stackPwUndeployed, Note: "Its passwords appear after deploy."},
		{ID: "k1", Name: "k3d-01", FrameID: "k1", State: stackPwCluster},
	}
}

func TestFindPasswordSetting(t *testing.T) {
	list := []nodePasswordInfo{{Name: "PMM_ADMIN_PASSWORD", Value: "sample-pmm-35"}}
	for _, name := range []string{"PMM_ADMIN_PASSWORD", "pmm_admin", " pmm_admin_password "} {
		if p, ok := findPasswordSetting(list, name); !ok || p.Value != "sample-pmm-35" {
			t.Errorf("%q did not find the setting", name)
		}
	}
	if _, ok := findPasswordSetting(list, "orders-lab"); ok {
		t.Error("a stack's name was taken for a setting")
	}
}

// The clusters are asked only when what is wanted can be in one.
func TestPickPasswordGroups(t *testing.T) {
	inCluster := []stackPwGroup{
		{Name: "orders-db", FrameID: "k1", State: stackPwReady, Accounts: []stackPwAccount{{User: "root", Password: "sample-root-41"}}},
		{Name: "billing-db", FrameID: "k1", State: stackPwReady}}
	broken := []stackPwGroup{{Name: "k3d-01", FrameID: "k1", State: stackPwError, Note: "The cluster did not answer."}}
	for _, c := range []struct {
		name, node string
		answer     []stackPwGroup
		asked      bool
		want       string
	}{
		{"everything", "", inCluster, true, "pxc-cluster-01 pmm-01 orders-db billing-db"},
		{"a cluster by name", "PXC-Cluster-01", inCluster, false, "pxc-cluster-01"},
		{"a member", "pxc-02", inCluster, false, "pxc-cluster-01"},
		{"a member's id", "n2", inCluster, false, "pxc-cluster-01"},
		{"a Kubernetes cluster", "k3d-01", inCluster, true, "orders-db billing-db"},
		{"a database in one", "orders-db", inCluster, true, "orders-db"},
		{"not there", "nothing", inCluster, true, ""},
		{"perhaps in the one that did not answer", "orders-db", broken, true, "k3d-01"},
	} {
		asked := false
		var got []string
		for _, g := range pickPasswordGroups(passwordTestGroups(), c.node, func([]stackPwGroup) []stackPwGroup { asked = true; return c.answer }) {
			got = append(got, g.Name)
		}
		if s := strings.Join(got, " "); s != c.want || asked != c.asked {
			t.Errorf("%s: got %q asked=%v, want %q asked=%v", c.name, s, asked, c.want, c.asked)
		}
	}
}

func TestPrintStackPasswords(t *testing.T) {
	groups := passwordTestGroups()[:2]
	groups[0].Accounts[0].Initial = true
	var w, notes strings.Builder
	printStackPasswords(&w, &notes, passwordsArg("orders lab")+" pxc-02", groups, false)
	if s := w.String(); strings.Contains(s, "sample-repl-16") || !strings.Contains(s, "administration, as set at deploy") || strings.Count(s, "pxc-cluster-01") != 1 {
		t.Errorf("table:\n%s", s)
	}
	if s := notes.String(); !strings.Contains(s, "1 more") || !strings.Contains(s, "dbcanvas passwords 'orders lab' pxc-02 --all") || !strings.Contains(s, "pmm-01: Its passwords appear after deploy.") {
		t.Errorf("notes:\n%s", s)
	}
	w.Reset()
	notes.Reset()
	printStackPasswords(&w, &notes, "orders-lab", groups, true)
	if !strings.Contains(w.String(), "sample-repl-16") || strings.Contains(notes.String(), "--all") {
		t.Errorf("--all left something out:\n%s%s", w.String(), notes.String())
	}
}
