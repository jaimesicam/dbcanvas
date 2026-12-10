package main

// logsummary_layer.go — the DBCanvas layer: for a bundle collected from a stack,
// what DBCanvas did and saw during the window, beside what the logs say.
//
// The stack's timeline (live_events) records node starts, stops and restarts with who asked,
// switchovers, Performance Sim faults, drills, Log Summary runs, and what the watcher saw: role
// changes, failovers, alerts. Laid over the lanes in its own colour, it can CONFIRM a reading
// ("confirmed by DBCanvas: killed by Performance Sim at 08:08:12") but never replaces it:
// turned off, the page shows exactly what the logs alone say (P7).

import (
	"net/http"
	"sort"
)

type lsLayerItem struct {
	At       float64 `json:"at"`
	Node     string  `json:"node,omitempty"` // the node's label, as the bundle names it
	Src      *int    `json:"src,omitempty"`  // the bundle's source for that node, when it has one
	Kind     string  `json:"kind"`           // action | switchover | failover | role | alert | resolved | drill | deploy
	Severity string  `json:"severity"`
	Title    string  `json:"title"`
	Detail   string  `json:"detail,omitempty"`
	Actor    string  `json:"actor,omitempty"`
}

type lsLayerConfirm struct {
	Incident string        `json:"incident"`
	Items    []lsLayerItem `json:"items"`
}

type lsLayer struct {
	Available bool             `json:"available"`
	Why       string           `json:"why,omitempty"`
	Stack     string           `json:"stack,omitempty"`
	Items     []lsLayerItem    `json:"items"`
	Confirms  []lsLayerConfirm `json:"confirms,omitempty"`
}

// lsLayerConfirming are the kinds of timeline entry that say something was DONE to a node:
// what can confirm a reading of the logs.
var lsLayerConfirming = map[string]bool{"action": true, "switchover": true, "drill": true, "failover": true}

func (a *App) handleLogLayer(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.lsOwned(w, r)
	if !ok {
		return
	}
	pub := rec.public()
	b := rec.parsed()
	out := lsLayer{Items: []lsLayerItem{}}
	if pub.StackID == 0 || b == nil {
		out.Why = "These logs were uploaded: DBCanvas did not run these servers, so there is nothing of its own to show. What is on the page is what the logs say."
		writeJSON(w, http.StatusOK, out)
		return
	}
	st, err := a.store.GetStack(pub.StackID)
	if err != nil {
		out.Why = "The stack these logs were read from is gone, and its timeline with it."
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Available, out.Stack = true, st.Name
	lo, hi := b.Summary.FirstTS-300, b.Summary.LastTS+300
	evs, _ := a.store.LiveEvents(st.ID, int64(lo), 1000)
	labels := map[string]string{}
	for _, n := range buildDoc(st).Nodes {
		labels[n.ID] = n.Label
	}
	srcOf := map[string]int{}
	for _, s := range b.Sources {
		srcOf[lsMongoShortHost(lsNode(b, s.Idx))] = s.Idx
	}
	for _, e := range evs {
		if float64(e.At) < lo || float64(e.At) > hi {
			continue
		}
		it := lsLayerItem{At: float64(e.At), Kind: e.Kind, Severity: e.Severity, Title: e.Title, Detail: e.Detail, Actor: e.Actor}
		if e.NodeID != "" {
			it.Node = lsOr(labels[e.NodeID], e.NodeID)
			if s, ok := srcOf[lsMongoShortHost(it.Node)]; ok {
				s := s
				it.Src = &s
			}
		}
		out.Items = append(out.Items, it)
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].At < out.Items[j].At })
	out.Confirms = lsLayerConfirmations(lsBuildIncidents(b), out.Items)
	writeJSON(w, http.StatusOK, out)
}

// lsLayerConfirmations pairs each incident with what DBCanvas did to its nodes around it.
func lsLayerConfirmations(incs []lsIncident, items []lsLayerItem) []lsLayerConfirm {
	var out []lsLayerConfirm
	for _, in := range incs {
		mine := map[int]bool{}
		for _, s := range in.Sources {
			mine[s] = true
		}
		c := lsLayerConfirm{Incident: in.ID}
		for _, it := range items {
			if lsLayerConfirming[it.Kind] && it.Src != nil && mine[*it.Src] && it.At >= in.From-90 && it.At <= in.To+30 {
				c.Items = append(c.Items, it)
			}
		}
		if len(c.Items) > 0 {
			out = append(out, c)
		}
	}
	return out
}
