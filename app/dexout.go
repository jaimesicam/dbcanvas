package main

// Database Explorer — hand-offs to the other tools: which node a connection's answer came from, so
// that Packets, Log Summary, Core dump and PMM open on that server, and not on the proxy in front.
//
//	dexoutcapture.go  capture a statement in Packets
//	dexoutpmm.go      the statement in PMM Query Analytics
//	dexoutcert.go     a write that lost to another cluster member, from the error logs
//	dexoutfigures.go  disk and memory of a node, for an error about them

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

func dexOutRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/node", Group: gExplorer, Handler: m((*App).handleDexOutNode),
			Summary: "The stack node behind a connection: ?session= gives the server a session is on, ?server= the one that calls itself that (as a session's server does). It is what Packets, Log Summary and Core dump take."},
		{Method: "POST", Path: "/api/dbexplorer/sessions/{ses}/capture/plan", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexOutCapturePlan),
			Summary: "Where a session's traffic can be captured: the proxy and the servers on its path, the filter for its connection at each, and whether it is encrypted. Nothing is started."},
		{Method: "POST", Path: "/api/dbexplorer/sessions/{ses}/capture", Group: gExplorer, Handler: m((*App).handleDexOutCaptureStart),
			Summary: "Capture a session's traffic along its path: {\"seconds\", \"statement\", \"plain\"}. Answers once every tap listens, so the statement can be run next. plain replaces the session with one without encryption, which is what makes the statement readable."},
		{Method: "POST", Path: "/api/dbexplorer/sessions/{ses}/capture/end", Group: gExplorer, Handler: m((*App).handleDexOutCaptureEnd),
			Summary: "End a capture this session started ({\"captureId\"}) and find its statement in it: the chain to open in Packets."},
		{Method: "POST", Path: "/api/dbexplorer/pmm", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexOutPMM),
			Summary: "A statement in PMM Query Analytics: {\"connectionId\", \"sessionId\", \"database\", \"statement\", \"atMs\"} gives the address of the page for that query, service and time."},
		{Method: "GET", Path: "/api/queryrun/accounts", Group: gQueryRun, Handler: m((*App).handleQueryRunAccounts),
			Summary: "The accounts a card can connect as on a server (?stackId=&nodeId=): those DBCanvas holds a password for. Names only."},
	}
}

// dexOutNode is a node as the other tools name it.
type dexOutNode struct {
	StackID int64  `json:"stackId"`
	NodeID  string `json:"nodeId"` // with #instance for one instance of an All-in-One node
	Label   string `json:"label"`
	Engine  string `json:"engine"`
	Type    string `json:"type"`
	Cluster bool   `json:"cluster,omitempty"` // a member of one: pausing it can get it evicted
	// NoCore is why no core can be taken of it, "" when one can.
	NoCore string `json:"noCore,omitempty"`

	node        string // the canvas node, without the instance
	containerID string
	t           dexTarget
}

// dexOutNodeOf is the node of the server a connection answers from. server is what the server calls
// itself (dexServerOf), needed behind a proxy only.
func (a *App) dexOutNodeOf(ctx context.Context, t dexTarget, server string) (dexOutNode, error) {
	switch {
	case t.K8s != nil:
		return dexOutNode{}, fmt.Errorf("this database runs inside Kubernetes: it is a pod, not a node of the stack")
	case t.Conn.Policy == dexPMMPolicy:
		return dexOutNode{}, fmt.Errorf("this is PMM's own database")
	}
	if dexThroughProxy(t) {
		m, ok := a.dexMemberByServer(ctx, t, server)
		if !ok {
			return dexOutNode{}, fmt.Errorf("which server is behind %s now is not known", t.Conn.Label)
		}
		t = m
	}
	n := dexOutNode{StackID: t.Stack.ID, NodeID: t.DialNodeID, node: t.DialNodeID, Label: t.Conn.Label, Engine: t.Conn.Engine, containerID: t.ContainerID, t: t}
	for _, d := range buildDoc(t.Stack).Nodes {
		if d.ID == n.node {
			n.Type, n.Cluster = d.Type, d.FrameID != ""
			if d.Type != "aio" {
				n.Label = d.Label
			}
		}
	}
	if ref, err := dexParseID(t.Conn.ID); err == nil && ref.Shape == dexShapeAIO {
		n.NodeID = aioJoinTarget(n.node, ref.Extra)
	}
	if coreTakeEngine(n.Type) == "" {
		n.NoCore = "A core is taken of a node with one database server on it."
	}
	return n, nil
}

// dexOutTarget is the target and the server name of a session, or of a connection without one.
func (a *App) dexOutTarget(ctx context.Context, sessionID, connID, server string) (dexTarget, string, error) {
	if sessionID != "" {
		if s, err := dexSessionGet(sessionID); err == nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			at := s.server
			// Behind ProxySQL the last statement says where it ran; the session has no server of its own.
			if s.watch != nil && s.watch.server != "" && s.Target.proxy() == "proxysql" {
				at = s.watch.server
			}
			return s.Target, firstNonEmpty(server, at), nil
		}
	}
	t, err := a.dexResolve(ctx, connID)
	return t, server, err
}

func (a *App) handleDexOutNode(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	q := r.URL.Query()
	t, server, err := a.dexOutTarget(ctx, q.Get("session"), r.PathValue("cid"), q.Get("server"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	n, err := a.dexOutNodeOf(ctx, t, server)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"why": capitalize(err.Error()) + "."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": n})
}
