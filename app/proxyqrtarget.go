package main

// proxyqrtarget.go — proxies as Query Runner and Benchmark targets.
//
// A load test through HAProxy, ProxySQL, PgBouncer or MySQL Router measures what an
// application would see, which is often the question: does the pool keep up, does the
// read/write split send the writes where they belong. The Database Explorer already knows
// every such endpoint — which container to dial, on which port, as which account
// (dbexplorer_discover.go) — so these targets are its connections, named by its own id.
//
// Like the Kubernetes targets they are kept out of listSQLTargets: that list is also the
// Packet Inspector's, which captures inside the database node's container.

import (
	"context"
	"fmt"
	"strings"
)

// proxyTargetPrefix marks a target id as a proxy endpoint: "proxy:" + the Explorer's
// connection id. Canvas node ids never contain a colon, so it cannot be mistaken for one.
const proxyTargetPrefix = "proxy:"

func proxyTargetID(connID string) string { return proxyTargetPrefix + connID }

// proxySplitTarget reports whether a target names a proxy endpoint, and its connection id.
func proxySplitTarget(target string) (string, bool) {
	return strings.CutPrefix(target, proxyTargetPrefix)
}

// isProxyConnKind is whether an Explorer connection is a proxy's endpoint.
func isProxyConnKind(kind string) bool {
	return kind == "proxysql" || kind == "pgbouncer" || strings.HasPrefix(kind, "haproxy-") || strings.HasPrefix(kind, "router-")
}

// listProxySQLTargets is every running proxy endpoint in front of a MySQL or PostgreSQL
// cluster, across the stacks this caller may reach.
func (a *App) listProxySQLTargets(ctx context.Context) []qrTarget {
	stacks, _ := a.store.ListStacks()
	out := []qrTarget{}
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		for _, t := range a.dexStackTargets(ctx, st) {
			c := t.Conn
			if !isProxyConnKind(c.Kind) || (c.Engine != dexMySQL && c.Engine != dexPostgres) {
				continue
			}
			out = append(out, qrTarget{
				StackID: st.ID, StackName: st.Name, NodeID: proxyTargetID(c.ID),
				Label: c.Label, Engine: c.Engine, Type: c.Kind, Host: c.Host, Port: c.Port,
				Via: c.Product, ReadOnly: c.ReadOnly,
			})
		}
	}
	return out
}

// resolveProxyTarget is resolveNodeCredsPort for a proxy endpoint: the proxy's container,
// its port, and the account the Explorer opens it with.
func (a *App) resolveProxyTarget(stackID int64, connID string) (engine, containerID, label, user, pass string, port int, err error) {
	ref, err := dexParseID(connID)
	if err != nil || ref.StackID != stackID {
		return "", "", "", "", "", 0, fmt.Errorf("proxy target not found")
	}
	t, err := a.dexResolve(context.Background(), connID)
	if err != nil {
		return "", "", "", "", "", 0, err
	}
	if !isProxyConnKind(t.Conn.Kind) || (t.Conn.Engine != dexMySQL && t.Conn.Engine != dexPostgres) {
		return "", "", "", "", "", 0, fmt.Errorf("%s is not a proxy in front of MySQL or PostgreSQL", t.Conn.Label)
	}
	return t.Conn.Engine, t.ContainerID, t.Conn.Label, t.User, t.Pass, t.Port, nil
}
