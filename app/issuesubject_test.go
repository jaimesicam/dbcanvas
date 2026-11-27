package main

import "testing"

func TestIssueSubjects(t *testing.T) {
	doc := designDoc{
		Nodes: []designNode{
			{ID: "n1", Label: "ps-repl-1"}, {ID: "n2", Label: "ps-repl-10"}, {ID: "n3", Label: "ps84"},
			{ID: "d1", Label: "twin"}, {ID: "d2", Label: "twin"},
		},
		Frames: []designFrame{{ID: "f1", Label: "ps-repl-cluster-01"}},
	}
	got := issueSubjects(doc, []issue{
		{Message: "Percona Server node ps84: binary log encryption needs 8.0.14"},
		{Message: "MySQL replication cluster ps-repl-cluster-01 needs at least one secondary"},
		{Message: "Node ps-repl-10 is set to Debian"},
		{Message: "Node ps-repl-1."},
		{Message: "Stack has no nodes to deploy"},
		{Message: "Node twin is wrong"},
		{Message: "Missing image dbcanvas/ps84-base"},
		{Message: "already attributed ps84", Subject: "keep"},
	})
	want := []string{"n3", "f1", "n2", "n1", "", "", "", "keep"}
	for i, w := range want {
		if got[i].Subject != w {
			t.Errorf("%q → %q, want %q", got[i].Message, got[i].Subject, w)
		}
	}
}

func TestIssueLinks(t *testing.T) {
	doc := designDoc{
		Nodes: []designNode{
			{ID: "px", Label: "proxysql-1"}, {ID: "m1", Label: "pxc-01-1", FrameID: "f1"}, {ID: "sim", Label: "support-sim"},
		},
		Frames: []designFrame{{ID: "f1", Label: "pxc-01"}},
		Edges: []designEdge{
			{ID: "e1", From: edgeEnd{Node: "f1"}, To: edgeEnd{Node: "px"}},
			{ID: "e2", From: edgeEnd{Node: "sim"}, To: edgeEnd{Node: "px"}},
		},
	}
	got := issueSubjects(doc, []issue{
		{Message: "ProxySQL proxysql-1 cannot front pxc-01: the versions differ"},
		{Message: "support-sim needs proxysql-1 to run first"},
		{Message: "pxc-01-1 and proxysql-1 disagree"}, // a member stands for its cluster's link
		{Message: "proxysql-1 is set to Debian"},      // one end only: no link
		{Message: "support-sim and pxc-01 are not linked"},
	})
	want := []string{"e1", "e2", "e1", "", ""}
	for i, w := range want {
		if got[i].Link != w {
			t.Errorf("%q → link %q, want %q", got[i].Message, got[i].Link, w)
		}
	}
}
