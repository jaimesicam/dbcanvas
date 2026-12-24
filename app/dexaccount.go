package main

// Database Explorer — the account a tab runs as, everywhere it runs something.
//
// A tab that runs as another account (dexRunAs) holds a session that signed in as it. Whatever
// the tab does beside that session, from describing a table to a full export, has to sign in the
// same way, or the page would show what the usual account sees. Three ways in:
//
//	a session           signed in once; dexSessionPeer is a second connection as the same account
//	a request's runAs   for what runs without a session (dexResolveAs)
//	dexSessionSide      the usual account on purpose: what watches a statement and ends it

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"
)

type dexRunAsKey struct{}

// dexWithRunAs carries the account of a request's body to dexWithConn.
func dexWithRunAs(r *http.Request, user string) *http.Request {
	if user == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), dexRunAsKey{}, user))
}

// dexResolveAs is dexResolve with the account to sign in as. It fails where that account is not
// one DBCanvas holds here: running as the usual one instead would be a wrong answer.
func (a *App) dexResolveAs(ctx context.Context, id, runAs string) (dexTarget, error) {
	t, err := a.dexResolve(ctx, id)
	if err != nil {
		return t, err
	}
	return a.dexRunAs(ctx, t, runAs)
}

// dexSessionPeer is a second connection to the session's server as the session's own account, for
// what the tab reads beside its session. Without another account it is the watching one.
func (a *App) dexSessionPeer(ctx context.Context, s *dexSession) (dexAdapter, error) {
	s.mu.Lock()
	as := s.runAs
	s.mu.Unlock()
	if as == "" {
		return a.dexSessionSide(ctx, s)
	}
	return a.dexSessionSecond(ctx, s, true)
}

// ---------------------------------------------------------------- which accounts there are

// dexHeldAccounts are the accounts DBCanvas holds for the server behind a connection, and why
// there is no choice where there is none. An endpoint in front of others (HAProxy, a router)
// signs in with a member's account, so the deployment is the one whose account this connection uses.
func (a *App) dexHeldAccounts(ctx context.Context, t dexTarget) (out []dexHeldAccount, why string) {
	out = []dexHeldAccount{}
	if t.K8s != nil {
		if t.Conn.Transport != "network" {
			return out, "This database is reached by running its client in its pod, where it signs in as one account only."
		}
		for _, c := range t.K8s.Accounts {
			if c.User != "" && c.Pass != "" {
				out = append(out, dexHeldAccount{Name: c.User, What: c.What, Current: c.User == t.User, pass: c.Pass})
			}
		}
		if t.proxy() == "proxysql" && len(out) > 1 {
			known, err := a.dexProxyUsers(ctx, t)
			if err != nil {
				return []dexHeldAccount{}, "Which accounts ProxySQL lets through could not be read."
			}
			out = slices.DeleteFunc(out, func(h dexHeldAccount) bool { return !h.Current && !known[h.Name] })
		}
		if len(out) < 2 {
			return []dexHeldAccount{}, "The operator's Secrets hold no other account that this endpoint takes."
		}
		return out, ""
	}
	if t.Conn.Policy == dexPMMPolicy {
		return out, "This is PMM's own database. DBCanvas reads it from inside the container as its owner, read only, and holds no other account of it."
	}
	if t.Conn.Transport != "network" || t.Stack.ID == 0 {
		return out, "This database is reached by running its client inside the container, where it signs in as one account only."
	}
	deps, err := a.store.ListDeployments(t.Stack.ID)
	if err != nil {
		return out, "The stack's accounts could not be read."
	}
	ref, _ := dexParseID(t.Conn.ID)
	sort.SliceStable(deps, func(i, j int) bool { return deps[i].NodeID == t.DialNodeID && deps[j].NodeID != t.DialNodeID })
	for _, d := range deps {
		if d.State != DeployRunning || ref.Shape == dexShapeAIO && d.NodeID != t.DialNodeID {
			continue
		}
		held := a.dexHeldOn(t, d, ref.Shape == dexShapeAIO)
		mine := false
		for i := range held {
			held[i].Current = held[i].Name == t.User
			mine = mine || held[i].Current && held[i].pass == t.Pass
		}
		if !mine {
			continue // another cluster's node
		}
		if t.proxy() == "proxysql" {
			known, err := a.dexProxyUsers(ctx, t)
			if err != nil {
				return out, "Which accounts ProxySQL lets through could not be read."
			}
			keep := held[:0]
			for _, h := range held {
				if h.Current || known[h.Name] {
					keep = append(keep, h)
				}
			}
			held = keep
			why = "ProxySQL lets through only the accounts in its list of users, and this is the only one of them that DBCanvas made. Pick a member's own connection to run as another."
		}
		if len(held) < 2 {
			return out, firstNonEmpty(why, "DBCanvas made only this account on this server.")
		}
		return held, ""
	}
	return out, "DBCanvas made only this account on this server."
}

// dexHeldOn are the accounts of one deployment, for the target's engine.
func (a *App) dexHeldOn(t dexTarget, d Deployment, aio bool) []dexHeldAccount {
	engine := t.Conn.Engine
	if engine == dexValkey {
		var cfg struct {
			MonitoredBy string `json:"monitoredBy"`
		}
		json.Unmarshal(d.Config, &cfg)
		out := []dexHeldAccount{{Name: "default", What: "administration", pass: t.Pass}}
		if t.Pass != valkeyPasswordFor(d) {
			return nil
		}
		if cfg.MonitoredBy != "" {
			var sec valkeySecrets
			json.Unmarshal(d.Secrets, &sec)
			out = append(out, dexHeldAccount{Name: "pmm", What: "monitoring, by PMM, reading only", pass: pmmAccountPassword(sec.PMMPassword)})
		}
		return out
	}
	if aio {
		switch engine {
		case dexPostgres: // the node's other keys are MySQL's (aioSecrets)
			s, _ := aioSecretsOf(d).pg()
			return []dexHeldAccount{{Name: s.Super(), What: "administration", pass: s.SuperPassword}, {Name: s.ReplUser, What: "replication", pass: s.ReplPassword}}
		case dexMongoDB:
			return []dexHeldAccount{{Name: t.User, What: "administration", pass: t.Pass}}
		}
		return dexHeldFrom(engine, d.Secrets)
	}
	if len(d.Secrets) == 0 || dexSecretsEngine(d.Secrets) != engine {
		return nil // another engine's node, whose lab passwords are the same
	}
	out := dexHeldFrom(engine, d.Secrets)
	if engine == dexMongoDB { // these two have their passwords kept, and are made only where they are used
		var cfg struct {
			MonitoredBy string `json:"monitoredBy"`
			BackupRepo  string `json:"backupRepo"`
		}
		json.Unmarshal(d.Config, &cfg)
		out = slices.DeleteFunc(out, func(h dexHeldAccount) bool {
			return h.Name == "pmm" && cfg.MonitoredBy == "" || h.Name == "pbm" && cfg.BackupRepo == ""
		})
	}
	return out
}

// dexProxyUsers are the accounts a ProxySQL node lets through, from its admin interface.
func (a *App) dexProxyUsers(ctx context.Context, t dexTarget) (map[string]bool, error) {
	proto := map[string]string{dexPostgres: "pgsql"}[t.Conn.Engine]
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := a.dexProxySQLAsk(ctx, t, "SELECT DISTINCT username FROM runtime_"+firstNonEmpty(proto, "mysql")+"_users WHERE active = 1 AND frontend = 1;")
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, r := range rows {
		m[r[0]] = true
	}
	return m, nil
}

// dexRunAs is the target with another of its accounts. "" keeps the one it has.
func (a *App) dexRunAs(ctx context.Context, t dexTarget, user string) (dexTarget, error) {
	if user == "" || user == t.User {
		return t, nil
	}
	held, why := a.dexHeldAccounts(ctx, t)
	for _, h := range held {
		if h.Name == user {
			t.User, t.Pass, t.Conn.User = h.Name, h.pass, h.Name
			return t, nil
		}
	}
	return t, fmt.Errorf("not run as %s: DBCanvas holds no password for that account on this connection. %s", user, why)
}

// GET /api/dbexplorer/connections/{cid}/accounts
func (a *App) handleDexHeld(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	t, err := a.dexResolve(ctx, r.PathValue("cid"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	held, why := a.dexHeldAccounts(ctx, t)
	writeJSON(w, http.StatusOK, map[string]any{"accounts": held, "why": why, "user": t.User})
}
