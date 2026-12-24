package main

import (
	"context"
	"encoding/json"
	"log"
)

// stackstate.go — what a stack is doing, read from its nodes, in one place.
//
// The stored status (draft, deployed, expired) only says that a deploy was started: it is
// "deployed" from the moment Deploy is pressed, while the nodes are still being built, and stays
// so when they fail. Everything that shows a stack's state — the canvas's header, the Stacks
// page, `dbcanvas ls` — shows stackStateOf instead, so they cannot disagree.

// The states of a stack. "running" is every built node running and finished.
const (
	stateNotDeployed = "not deployed" // never deployed, or taken down
	stateExpired     = "expired"      // its TTL ran out and it was torn down
	stateDeploying   = "deploying"    // a node is waiting to be built, or being built
	stateFailed      = "failed"       // nothing is being built any more, and a node failed
	stateConfiguring = "configuring"  // every node is up, and one is still being set up (an operator building its database)
	stateRunning     = "running"
	statePartial     = "partial" // some nodes are stopped
	stateStopped     = "stopped" // all of them are
)

type stackNodeCount struct {
	Total   int `json:"total"` // on the canvas
	Running int `json:"running"`
	Error   int `json:"error"`
	// Pending are the nodes a deploy is still building; Configuring run, and DBCanvas is not
	// finished with them (provProgress.Configuring), so they are counted in Running too.
	Pending     int `json:"pending"`
	Configuring int `json:"configuring"`
	Stopped     int `json:"stopped"`
	// Warnings are the running nodes a part of whose set-up was skipped (provProgress.Warnings).
	Warnings int `json:"warnings"`
}

// countNodes counts a stack's deployments by what they are doing. total is the canvas's nodes.
func countNodes(total int, deps []Deployment) stackNodeCount {
	c := stackNodeCount{Total: total}
	for _, d := range deps {
		switch d.State {
		case DeployPending, DeployProvisioning:
			c.Pending++
		case DeployError:
			c.Error++
		case DeployStopped:
			c.Stopped++
		case DeployRunning:
			c.Running++
			p := progressOf(d)
			if p.Configuring {
				c.Configuring++
			}
			if len(p.Warnings) > 0 {
				c.Warnings++
			}
		}
	}
	return c
}

// configPhase is what a stack's configuring nodes are waiting for, for a header to name.
func configPhase(deps []Deployment) string {
	for _, d := range deps {
		if p := progressOf(d); d.State == DeployRunning && p.Configuring && p.ConfigPhase != "" {
			return p.ConfigPhase
		}
	}
	return ""
}

func progressOf(d Deployment) provProgress {
	var p provProgress
	if len(d.Progress) > 0 {
		json.Unmarshal(d.Progress, &p)
	}
	return p
}

// stackStateOf is a stack's state from its stored status and its nodes. A deploy is over before
// it is judged: while a node is still being built the stack is deploying, whatever else failed.
func stackStateOf(status string, n stackNodeCount) string {
	switch {
	case status == StackExpired:
		return stateExpired
	case n.Pending > 0:
		return stateDeploying
	case n.Error > 0:
		return stateFailed
	case n.Configuring > 0:
		return stateConfiguring
	case n.Running > 0 && n.Stopped > 0:
		return statePartial
	case n.Running > 0:
		return stateRunning
	case n.Stopped > 0:
		return stateStopped
	case status == StackDeployed && n.Total > 0:
		return stateDeploying // its first node is not recorded yet
	}
	return stateNotDeployed
}

// ---------------------------------------------------------------------------- skipped set-up

// provWarning is a part of a node's set-up the deploy skipped: the node runs without it. The
// canvas marks the node, its panel shows Text and Fix, and a deploy finishes what it can
// (finishSetup).
type provWarning struct {
	Kind string `json:"kind"` // warnKeycloak | warnDirectory | warnOperator | warnInterrupted
	Text string `json:"text"`
	Fix  string `json:"fix"`
}

const (
	warnKeycloak    = "keycloak"    // Keycloak sign-in
	warnDirectory   = "directory"   // LDAP or Kerberos sign-in
	warnOperator    = "operator"    // an operator's cluster that has not reported ready
	warnInterrupted = "interrupted" // DBCanvas stopped while it was configuring the node
)

// What finishes a skipped sign-in: a deploy, on a node of its own; a cluster is not changed by one.
const (
	fixDeployAgain    = "Make sure the node it signs in with is running, then deploy the stack again: the deploy finishes this step and keeps the data."
	fixClusterAgain   = "A deploy does not change a cluster that runs. Make sure the node it signs in with is running, then delete the cluster and deploy it again."
	fixMemberAgain    = "Delete this member, add it again and deploy."
	fixKeycloakRealm  = "Create the realm, the client and the users in Keycloak's console, from a browser inside the stack."
	fixOperatorAgain  = "The operator goes on by itself. Its log and the pods say what it waits for; deploying the stack again checks it once more."
	fixInterruptAgain = "Deploy the stack again: the deploy checks this step and finishes it."
)

// setWarning adds a warning, in place of an earlier one of its kind.
func (p *provProgress) setWarning(w provWarning) {
	p.dropWarning(w.Kind)
	p.Warnings = append(p.Warnings, w)
}

func (p *provProgress) dropWarning(kind string) {
	var keep []provWarning
	for _, w := range p.Warnings {
		if w.Kind != kind {
			keep = append(keep, w)
		}
	}
	p.Warnings = keep
}

// signInWarning is the log line and the warning of a sign-in that was not set up.
func signInWarning(kind string, err error, fix string) (string, provWarning) {
	line, what := "directory authentication skipped: ", "Directory sign-in is not set up: "
	if kind == warnKeycloak {
		line, what = "Keycloak OIDC skipped: ", "Keycloak sign-in is not set up: "
	}
	return line + err.Error(), provWarning{Kind: kind, Text: what + err.Error(), Fix: fix}
}

// signInSkipped records a sign-in the deploy could not set up on a node that runs without it.
func (pr *pxcProg) signInSkipped(kind string, err error, fix string) {
	line, w := signInWarning(kind, err, fix)
	if pr.relay == nil {
		pr.p.setWarning(w)
	}
	pr.logln(line)
}

// unfinishedNodes are the running nodes a deploy still has something to finish on: a sign-in on a
// node of its own, an operator's cluster that was not ready, a step a restart interrupted.
func unfinishedNodes(doc designDoc, deps []Deployment) map[string]provWarning {
	dep := map[string]Deployment{}
	for _, d := range deps {
		dep[d.NodeID] = d
	}
	out := map[string]provWarning{}
	for _, n := range doc.Nodes {
		d, ok := dep[n.ID]
		if !ok || d.State != DeployRunning || d.ContainerID == "" {
			continue
		}
		for _, w := range progressOf(d).Warnings {
			if w.Kind == warnOperator || w.Kind == warnInterrupted || canFinishSignIn(n, w.Kind) {
				out[n.ID] = w
				break
			}
		}
	}
	return out
}

// canFinishSignIn is whether a deploy can run a skipped sign-in step again on a node that runs:
// on a node of its own that still asks for it. A cluster's members load the plugins in an order
// that belongs to building it (clusterauth.go).
func canFinishSignIn(n designNode, kind string) bool {
	if n.FrameID != "" {
		return false
	}
	switch kind {
	case warnKeycloak:
		return n.EnableOIDC && (n.Type == "ps" || n.Type == "pg" || n.Type == "pmm")
	case warnDirectory:
		return (n.LdapAuth || n.KerberosAuth) && (n.Type == "ps" || n.Type == "pg" || n.Type == "psm" || n.Type == "pmm")
	}
	return false
}

// finishSetup finishes what earlier deploys skipped on nodes that run, each node in a goroutine of
// the run. deps are the deployments as they were when this deploy began.
func (a *App) finishSetup(st Stack, doc designDoc, deps []Deployment) {
	todo := unfinishedNodes(doc, deps)
	byID := map[string]designNode{}
	for _, n := range doc.Nodes {
		byID[n.ID] = n
	}
	frames := map[string]bool{}
	for _, d := range deps {
		if _, ok := todo[d.NodeID]; !ok {
			continue
		}
		n := byID[d.NodeID]
		p := progressOf(d)
		pr := &pxcProg{a: a, stackID: st.ID, nodeID: d.NodeID, p: &p}
		p.dropWarning(warnInterrupted) // its own step runs again in this deploy (replication, a standby)
		if n.FrameID != "" {
			pr.save()
			if f, ok := k3dFrameByID(doc, n.FrameID); ok && f.Type == "k3d" && !frames[f.ID] {
				frames[f.ID] = true
				a.finishK3DFrame(st, doc, f)
			}
			continue
		}
		left := false
		for _, w := range p.Warnings {
			left = left || canFinishSignIn(n, w.Kind)
		}
		if !left {
			pr.save()
			continue
		}
		p.Configuring, p.ConfigPhase = true, "finishing the sign-in set-up"
		pr.save()
		ctx, end := a.deployScope(st.ID, a.nodeEngine(st, n.Type))
		go func(n designNode, d Deployment) {
			defer end()
			a.finishSignIn(ctx, st, doc, n, d, pr)
			pr.p.Configuring, pr.p.ConfigPhase = false, ""
			pr.phase("Running", 100)
			log.Printf("stack %d %s: sign-in set-up run again, %d warning(s) left", st.ID, n.Label, len(pr.p.Warnings))
		}(n, d)
	}
}

// finishSignIn runs the skipped sign-in steps of a node of its own again. What still fails keeps
// its warning, with the reason it failed this time.
func (a *App) finishSignIn(ctx context.Context, st Stack, doc designDoc, n designNode, d Deployment, pr *pxcProg) {
	for _, w := range append([]provWarning(nil), pr.p.Warnings...) {
		if !canFinishSignIn(n, w.Kind) {
			continue
		}
		var err error
		switch {
		case w.Kind == warnDirectory && n.Type == "pmm":
			err = a.pmmConfigureLDAP(ctx, st, n, doc, d.ContainerID, pr.phase, pr.logln)
		case w.Kind == warnKeycloak && n.Type == "pmm":
			err = a.pmmConfigureOIDC(ctx, st, n, doc, d.ContainerID, pr.phase, pr.logln)
		case w.Kind == warnDirectory:
			var sec pxcSecrets
			if n.Type == "ps" {
				json.Unmarshal(d.Secrets, &sec) // the password the server was built with
			}
			err = a.applyDirectoryAuth(ctx, st, n, doc, d.ContainerID, n.Type, sec.RootPassword, pr)
		case w.Kind == warnKeycloak && n.Type == "ps":
			var sec pxcSecrets
			json.Unmarshal(d.Secrets, &sec)
			err = a.applyMySQLOIDC(ctx, st, n, doc, d.ContainerID, sec, pr)
		case w.Kind == warnKeycloak && n.Type == "pg":
			err = a.applyPGOIDC(ctx, st, n, doc, d.ContainerID, pgServiceName(n.OS, n.PGMajor), pr)
		}
		if err != nil {
			pr.signInSkipped(w.Kind, err, w.Fix)
			continue
		}
		pr.p.dropWarning(w.Kind)
	}
}

// finishK3DFrame waits once more for an operator's cluster that was not ready when the deploy
// that built it ended.
func (a *App) finishK3DFrame(st Stack, doc designDoc, f designFrame) {
	cfg, serverID, ok := a.k3dServerConfig(st.ID, doc, f.ID)
	if !ok {
		return
	}
	var members []designNode
	for _, n := range doc.Nodes {
		if n.FrameID == f.ID && n.Type == "k3d" {
			members = append(members, n)
		}
	}
	ctx, end := a.deployScope(st.ID, a.nodeEngine(st, "k3d"))
	go func() {
		defer end()
		a.k3dWaitClusterReady(ctx, st, f, members, cfg, serverID)
	}()
}

// finishWhy says what a deploy does for a node with an unfinished step.
func finishWhy(n designNode, w provWarning) string {
	if w.Kind != warnKeycloak && w.Kind != warnDirectory {
		return w.Text + " — checked again, nothing is rebuilt"
	}
	what := "its database server"
	if n.Type == "pmm" {
		what = "Grafana"
	}
	return w.Text + " — set up again; it restarts " + what + " and keeps the data"
}
