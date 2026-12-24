package main

import (
	"net/http"
)

// stackpasswords.go — every account of one stack and its password, in one list: the stack page's
// Passwords panel and `dbcanvas passwords STACK`.
//
// Ordinary nodes are read from what their deployment recorded (stackpasswords_nodes.go), which is
// what the node was built with, whatever the settings say today. Kubernetes clusters are asked
// (stackpasswords_k8s.go): their operators generate and change passwords themselves. A cluster is
// a request of its own, so one that is slow or stopped does not hold up the rest.
//
// Hide secrets masks these answers for guests by JSON key (scrubJSON, share.go): the password is
// under "password", and no key above it may name a credential, or everything below it is masked.

// The states of a group.
const (
	stackPwReady      = "ready"
	stackPwUndeployed = "undeployed" // its passwords appear after deploy
	stackPwCluster    = "cluster"    // a Kubernetes cluster, to be asked for on its own
	stackPwError      = "error"      // Note says why it could not be read
)

// stackPwGroup is one node, one database cluster whose members share accounts, or one database
// in a Kubernetes cluster.
type stackPwGroup struct {
	ID       string           `json:"id"`                // unique in the answer
	Name     string           `json:"name"`              // the node's or cluster's name
	Kind     string           `json:"kind"`              // "PXC · 3 nodes", "PMM server"
	Type     string           `json:"type"`              // the design's node or frame type, for its icon
	NodeIDs  []string         `json:"nodeIds"`           // design node ids; the first is the one to open
	Nodes    []string         `json:"nodes"`             // the names of those nodes
	FrameID  string           `json:"frameId,omitempty"` // the design frame, when it is one
	State    string           `json:"state"`
	Note     string           `json:"note,omitempty"` // a sentence for the reader
	Accounts []stackPwAccount `json:"accounts"`
}

// stackPwAccount is one account.
type stackPwAccount struct {
	User     string `json:"user"` // the account, or what the value is ("root token") where there is none
	Password string `json:"password"`
	Use      string `json:"use"`                // what it is for: "applications", "health checks"
	Internal bool   `json:"internal,omitempty"` // DBCanvas or the operator uses it, people seldom do
	Initial  bool   `json:"initial,omitempty"`  // as set at deploy: a later change is not known here
	From     string `json:"from,omitempty"`     // where in Kubernetes it was read: "namespace/name"
	// Command signs in, asking for the password rather than holding it; Link is a page to sign in on.
	Command string `json:"command,omitempty"`
	Link    string `json:"link,omitempty"`
}

// handleStackPasswords lists the accounts of the stack's ordinary nodes, and names its Kubernetes
// clusters (stackPwCluster) for handleStackClusterPasswords.
func (a *App) handleStackPasswords(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	groups, err := a.stackNodePasswords(st)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to read the stack's deployments")
		return
	}
	groups = append(groups, a.stackPasswordClusters(st)...)
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

// handleStackClusterPasswords reads one Kubernetes cluster's accounts from it, now.
func (a *App) handleStackClusterPasswords(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	groups, found := a.stackClusterPasswords(r.Context(), st, r.PathValue("fid"))
	if !found {
		writeErr(w, http.StatusNotFound, "no such Kubernetes cluster in this stack")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}
