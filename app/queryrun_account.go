package main

// Query Runner — the account a card connects as (Database Explorer spec, D12): any of those DBCanvas
// holds a password for on the card's server, the same list as the Explorer's Run as.
//
// The run's own connection to a server, which reads the gates, the locks and the evidence and ends
// statements, stays the usual account's: an application's account may not be allowed any of it.

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// qrAccountTarget is a card's server as the Explorer knows it.
func (a *App) qrAccountTarget(ctx context.Context, stackID int64, nodeID string) (dexTarget, error) {
	if _, ok := k8sSplitTarget(nodeID); ok {
		return dexTarget{}, fmt.Errorf("only the operator's own account is known for a database in Kubernetes")
	}
	id, proxy := proxySplitTarget(nodeID)
	if !proxy {
		ref := dexRef{StackID: stackID, Shape: dexShapeNode, Target: nodeID}
		if node, inst := aioSplitTarget(nodeID); inst != "" {
			ref = dexRef{StackID: stackID, Shape: dexShapeAIO, Target: node, Extra: inst}
		}
		id = ref.String()
	}
	t, err := a.dexResolve(ctx, id)
	if err == nil && t.Stack.ID != stackID {
		return dexTarget{}, fmt.Errorf("that server is not in this stack")
	}
	return t, err
}

// qrSetAccount gives a card's target the account it asks for.
func (a *App) qrSetAccount(t *qrTargetConn, spec qrCardSpec) error {
	if spec.Account == "" || t.k8s == nil && spec.Account == t.user || t.k8s != nil && spec.Account == t.k8s.User {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, err := a.qrAccountTarget(ctx, spec.StackID, spec.NodeID)
	if err != nil {
		return err
	}
	if d, err = a.dexRunAs(ctx, d, spec.Account); err != nil {
		return err
	}
	t.as, t.asPass = d.User, d.Pass
	return nil
}

func (a *App) handleQueryRunAccounts(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	stackID, _ := strconv.ParseInt(r.URL.Query().Get("stackId"), 10, 64)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	t, err := a.qrAccountTarget(ctx, stackID, r.URL.Query().Get("nodeId"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"accounts": []dexHeldAccount{}, "why": capitalize(err.Error()) + "."})
		return
	}
	held, why := a.dexHeldAccounts(ctx, t)
	writeJSON(w, http.StatusOK, map[string]any{"accounts": held, "why": why, "user": t.User})
}
