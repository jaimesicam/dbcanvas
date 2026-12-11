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
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	// Samples are the watcher's, one series per source it can be matched to: the thin strip
	// under each lane (role, lag, QPS, problems).
	Samples []lsLayerSeries `json:"samples,omitempty"`
	// Sims are the Performance Sim runs that overlap the window: throughput, p99 and errors.
	Sims []lsLayerSim `json:"sims,omitempty"`
}

type lsLayerSample struct {
	At       int64    `json:"at"`
	State    string   `json:"state,omitempty"`
	Role     string   `json:"role,omitempty"`
	Lag      *float64 `json:"lag,omitempty"`
	QPS      *float64 `json:"qps,omitempty"`
	Problems int      `json:"problems,omitempty"`
}

type lsLayerSeries struct {
	Src    int             `json:"src"`
	Node   string          `json:"node"`
	Points []lsLayerSample `json:"points"`
}

type lsLayerSimPoint struct {
	T    int64   `json:"t"`
	Thr  float64 `json:"thr"`
	P99  float64 `json:"p99"`
	Errs float64 `json:"errs"`
}

type lsLayerSim struct {
	Node   string            `json:"node"`
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Start  int64             `json:"start"`
	End    int64             `json:"end"`
	Result string            `json:"result,omitempty"`
	Points []lsLayerSimPoint `json:"points"`
}

// lsLayerMaxPoints bounds a series: a day of 30-second samples is 2,880, and the strip is a
// few hundred pixels wide.
const lsLayerMaxPoints = 600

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
	if smp, err := a.store.LiveSamples(st.ID, int64(lo)); err == nil {
		out.Samples = lsLayerSamples(smp, labels, srcOf, lo, hi)
	}
	for _, n := range buildDoc(st).Nodes {
		if n.Type != "perfsim" {
			continue
		}
		if dir, err := perfSimRunDir(st.ID, n.ID); err == nil {
			out.Sims = append(out.Sims, lsLayerSims(dir, n.Label, int64(lo), int64(hi))...)
		}
	}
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

// lsLayerSamples turns the watcher's samples into one series per source of the bundle,
// inside the window and thinned to what a strip can show (role changes always kept).
func lsLayerSamples(smp map[string][]liveSampleRow, labels map[string]string, srcOf map[string]int, lo, hi float64) []lsLayerSeries {
	var out []lsLayerSeries
	for nid, rows := range smp {
		label := lsOr(labels[nid], nid)
		src, ok := srcOf[lsMongoShortHost(label)]
		if !ok {
			continue
		}
		var pts []lsLayerSample
		for _, r := range rows {
			if float64(r.At) < lo || float64(r.At) > hi {
				continue
			}
			pts = append(pts, lsLayerSample{At: r.At, State: r.State, Role: r.Role, Lag: r.Lag, QPS: r.QPS, Problems: r.Problems})
		}
		if len(pts) == 0 {
			continue
		}
		if len(pts) > lsLayerMaxPoints {
			step := (len(pts) + lsLayerMaxPoints - 1) / lsLayerMaxPoints
			var thin []lsLayerSample
			for i, p := range pts {
				if i%step == 0 || i == len(pts)-1 || (i > 0 && (p.Role != pts[i-1].Role || p.State != pts[i-1].State)) {
					thin = append(thin, p)
				}
			}
			pts = thin
		}
		out = append(out, lsLayerSeries{Src: src, Node: label, Points: pts})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Src < out[j].Src })
	return out
}

// lsLayerSims reads the archived Performance Sim runs of one sim node that overlap the
// window. A run file is the sim's whole record; only its per-second points are kept.
func lsLayerSims(dir, node string, lo, hi int64) []lsLayerSim {
	ents, _ := os.ReadDir(dir)
	var out []lsLayerSim
	for _, e := range ents {
		id := strings.TrimSuffix(e.Name(), ".json")
		if !perfSimRunID.MatchString(id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var run struct {
			perfSimRunSummary
			Points []lsLayerSimPoint `json:"points"`
		}
		if json.Unmarshal(raw, &run) != nil || run.End < lo || run.Start > hi {
			continue
		}
		pts := run.Points[:0:0]
		for _, p := range run.Points {
			if p.T >= lo && p.T <= hi {
				pts = append(pts, p)
			}
		}
		if len(pts) > lsLayerMaxPoints {
			step := (len(pts) + lsLayerMaxPoints - 1) / lsLayerMaxPoints
			var thin []lsLayerSimPoint
			for i, p := range pts {
				if i%step == 0 {
					thin = append(thin, p)
				}
			}
			pts = thin
		}
		out = append(out, lsLayerSim{Node: node, ID: run.ID, Name: run.Name, Start: run.Start, End: run.End, Result: run.Result, Points: pts})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}
