package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// k8sfollow.go: who is at the other end of a Kubernetes States socket. Anybody who may read a
// cluster may follow it; a socket outlives the check that opened it, so what may have changed
// since is asked again: whether a guest is still in the session, and whether they have control.

const k8sFollowCheck = 10 * time.Second

type k8sWho struct {
	a *App
	r *http.Request
	p principal
}

func (a *App) k8sFollowerOf(r *http.Request) k8sWho {
	p, _ := principalOf(r)
	return k8sWho{a, r, p}
}

// mayWrite says whether they may change what is recorded, watched or asked of the databases.
func (f k8sWho) mayWrite() bool {
	switch {
	case f.p.Guest != nil:
		return f.mayRead() && shareHubs.controller(f.p.Guest.SessionID) == f.p.Guest.GuestID
	case f.p.Token != nil:
		return scopeAllows(f.p.Token.Scope, ScopeWrite)
	}
	return true
}

// mayRead is false once a guest left, was removed or the session ended, and once a token was
// revoked or has run out.
func (f k8sWho) mayRead() bool {
	switch {
	case f.p.Guest != nil:
		_, _, _, err := f.a.guestAuth(f.r)
		return err == nil
	case f.p.Token != nil:
		_, _, err := f.a.tokenAuth(f.r)
		return err == nil
	}
	return true
}

// untilOut ends a followed stream when they may no longer read it.
func (f k8sWho) untilOut(ctx context.Context, end func()) {
	t := time.NewTicker(k8sFollowCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !f.mayRead() {
				end()
				return
			}
		}
	}
}

// shown is a message as they may see it: a session that hides passwords hides them here as it
// does in every JSON answer (share.go).
func (f k8sWho) shown(b []byte) []byte {
	if f.p.Guest == nil || !f.p.Guest.HideSecrets {
		return b
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return b
	}
	return mustJSON(scrubJSON(v, false))
}

// k8sWatchedUnseen counts the clusters that somebody asked to go on being recorded, or to be told
// about: the service stays up for them (soloservice.go).
func (a *App) k8sWatchedUnseen() (n int) {
	k8sWatchers.Lock()
	var list []*k8sWatcher
	for _, w := range k8sWatchers.m {
		list = append(list, w)
	}
	k8sWatchers.Unlock()
	for _, w := range list {
		waiting := a.k8sAlarmsWaiting(w.t.ID)
		w.mu.Lock()
		if waiting || time.Now().Before(w.keepUntil) {
			n++
		}
		w.mu.Unlock()
	}
	return n
}
