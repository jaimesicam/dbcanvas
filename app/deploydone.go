package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// deploydone.go — the notification that ends a deploy.
//
// The deploy handler says "Deployment started" and returns; the nodes are built in
// goroutines afterwards. Without an end the bell and the Dashboard's Recent activity only
// ever showed the start, and whether a stack came up had to be read off the canvas. This
// waits for the run to settle and says how it ended, once: complete, or failed with the
// nodes that failed.
//
// "Settled" is the CLI's rule (waitDeploy): no node pending, provisioning, or running but
// still configuring. A node can go on configuring after its provisioner returned (an
// operator cluster creating its pods), so the provisioners returning is not enough.

// deploySettlePoll is how often a finished run's nodes are re-read; deploySettleMax is how
// long they may take to settle before the run is left unreported.
var (
	deploySettlePoll = 5 * time.Second
	deploySettleMax  = 3 * time.Hour
)

// deployOutcome reads a stack's deployments. done is false while any node is still being
// built or configured; once it is true, severity, title and body are the notification.
func deployOutcome(name string, deps []Deployment, labels map[string]string) (done bool, severity, title, body string) {
	if len(deps) == 0 {
		return false, "", "", ""
	}
	var failed []string
	var warned []string
	stopped := 0
	for _, d := range deps {
		switch d.State {
		case DeployPending, DeployProvisioning:
			return false, "", "", ""
		case DeployRunning:
			p := progressOf(d)
			if p.Configuring {
				return false, "", "", ""
			}
			for _, w := range p.Warnings {
				warned = append(warned, firstNonEmpty(labels[d.NodeID], d.NodeID)+": "+strings.TrimSuffix(w.Text, "."))
			}
		case DeployError:
			failed = append(failed, firstNonEmpty(labels[d.NodeID], d.NodeID))
		case DeployStopped:
			stopped++ // stopped before this deploy, and left as it was
		}
	}
	n := len(deps)
	if len(failed) > 0 {
		return true, "error", "Deployment failed",
			fmt.Sprintf("%s: %d of %d %s failed: %s.", name, len(failed), n, plural(n, "node", "nodes"), strings.Join(failed, ", "))
	}
	up := n - stopped
	body = fmt.Sprintf("%s: %d %s running", name, up, plural(up, "node", "nodes"))
	if stopped > 0 {
		body += fmt.Sprintf(", %d stopped", stopped)
	}
	if len(warned) > 0 {
		return true, "warning", "Deployment complete, with warnings", body + ". " + strings.Join(warned, ". ") + "."
	}
	return true, "success", "Deployment complete", body + "."
}

// reportDeployOutcome waits for the stack's nodes to settle and notifies how the deploy
// ended. It says nothing when the stack is destroyed or deployed again meanwhile: the
// destroy has its own notification, and the next deploy reports for itself.
func (a *App) reportDeployOutcome(stackID int64) {
	if a.store == nil {
		return
	}
	for deadline := time.Now().Add(deploySettleMax); time.Now().Before(deadline); time.Sleep(deploySettlePoll) {
		if _, again := a.deploys.Load(stackID); again {
			return
		}
		st, err := a.store.GetStack(stackID)
		if err != nil {
			return
		}
		deps, err := a.store.ListDeployments(stackID)
		if err != nil || len(deps) == 0 {
			return
		}
		labels := map[string]string{}
		var doc designDoc
		if json.Unmarshal(st.Design, &doc) == nil {
			for _, n := range doc.Nodes {
				labels[n.ID] = n.Label
			}
		}
		if done, sev, title, body := deployOutcome(st.Name, deps, labels); done {
			typ := "stack.deployed"
			if sev == "error" {
				typ = "stack.deployfailed"
			}
			a.notify(Notification{Type: typ, Severity: sev, Title: title, Body: body, StackID: stackID, Replaces: deployStarted})
			a.recordStackEvent(stackID, "", "deploy", sev, title, body, "")
			return
		}
	}
}
