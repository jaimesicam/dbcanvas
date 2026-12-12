package main

// The links between members: how each member of a set saw each other one over a window.
//
// Every member asks every other for a heartbeat every two seconds and records the round
// trip and whether it got an answer. Seen from each member in turn, that is a matrix: a
// slow or broken link shows on one row or one column, and which tells whether it is the
// member, its network, or the one watching.

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"sync"
)

// mdLink is one member as another saw it.
type mdLink struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Ping is the median round trip of the window and PingMax the highest, in ms; NaN
	// (null) when it was never measured.
	Ping    *float64 `json:"ping"`
	PingMax *float64 `json:"pingMax"`
	// Down is the seconds it was seen as unreachable (health 0); States the states it was
	// seen in, most of the window first.
	Down float64 `json:"down"`
	// Slow is the seconds the round trip was 50 ms or more while it answered.
	Slow   float64  `json:"slow"`
	States []string `json:"states,omitempty"`
}

// mdSetLinks is one replica set's matrix.
type mdSetLinks struct {
	Set     string   `json:"set"`
	Members []string `json:"members"`
	// Observers are the members whose own capture is in the workspace: only they have a
	// row.
	Observers []string `json:"observers"`
	Links     []mdLink `json:"links"`
}

const mdLinkBuckets = 240

func (ws *mdWorkspace) links(from, to float64) []mdSetLinks {
	ws.bind()
	sets := map[string]*mdSetLinks{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.Capture == "" || n.ReplSet == "" || n.Anatomy == nil {
			continue
		}
		mu.Lock()
		sl := sets[n.ReplSet]
		if sl == nil {
			sl = &mdSetLinks{Set: n.ReplSet}
			sets[n.ReplSet] = sl
		}
		sl.Observers = append(sl.Observers, n.Label)
		for _, m := range n.Anatomy.Members {
			name := m.Name
			if name == "" {
				name = "member " + strconv.Itoa(m.ID)
			}
			if !mlHas(sl.Members, name) {
				sl.Members = append(sl.Members, name)
			}
		}
		mu.Unlock()
		wg.Add(1)
		go func(n *mdNode) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c, err := n.capture()
			if err != nil {
				return
			}
			f, t := from, to
			if f <= 0 || f < c.anatomy().From {
				f = c.anatomy().From
			}
			if t <= 0 || t > c.anatomy().To {
				t = c.anatomy().To
			}
			if t <= f {
				return
			}
			var names []string
			for _, m := range n.Anatomy.Members {
				if m.Self {
					continue
				}
				p := "replSetGetStatus.members." + strconv.Itoa(m.Idx) + "."
				for _, k := range []string{"pingMs", "health"} {
					if c.has(p + k) {
						names = append(names, p+k)
					}
				}
			}
			if len(names) == 0 {
				return
			}
			_, bk, err := c.buckets(names, f, t, mdLinkBuckets)
			if err != nil {
				return
			}
			col := map[string]*fsBuckets{}
			for i := range bk {
				col[bk[i].Name] = &bk[i]
			}
			width := (t - f) / mdLinkBuckets
			var out []mdLink
			for _, m := range n.Anatomy.Members {
				if m.Self {
					continue
				}
				name := m.Name
				if name == "" {
					name = "member " + strconv.Itoa(m.ID)
				}
				l := mdLink{From: n.Label, To: name}
				p := "replSetGetStatus.members." + strconv.Itoa(m.Idx) + "."
				if b := col[p+"pingMs"]; b != nil {
					var vals []float64
					hi := math.NaN()
					for k := range b.Avg {
						// A member that cannot be reached has no round trip: its figure
						// is a sentinel or the last one, not a measurement.
						if h := col[p+"health"]; h != nil && h.Min[k] == 0 {
							continue
						}
						if v := b.Avg[k]; !math.IsNaN(v) && v >= 0 && v < 1<<40 {
							vals = append(vals, v)
							if v >= 50 {
								l.Slow += width
							}
						}
						if v := b.Max[k]; !math.IsNaN(v) && v >= 0 && v < 1<<40 && (math.IsNaN(hi) || v > hi) {
							hi = v
						}
					}
					if len(vals) > 0 {
						sort.Float64s(vals)
						med := vals[len(vals)/2]
						if math.IsNaN(hi) {
							hi = med
						}
						l.Ping, l.PingMax = &med, &hi
					}
				}
				if h := col[p+"health"]; h != nil {
					for k := range h.Min {
						if h.Min[k] == 0 && !math.IsNaN(h.Avg[k]) {
							// The share of the bucket it was down, from the mean of 0s and 1s.
							l.Down += (1 - h.Avg[k]) * width
						}
					}
				}
				byState := map[string]float64{}
				for _, sp := range m.Spells {
					a, b := math.Max(sp.From, f), math.Min(sp.To, t)
					if b > a {
						byState[sp.Name] += b - a
					}
				}
				for s := range byState {
					l.States = append(l.States, s)
				}
				sort.Slice(l.States, func(i, j int) bool { return byState[l.States[i]] > byState[l.States[j]] })
				out = append(out, l)
			}
			mu.Lock()
			sets[n.ReplSet].Links = append(sets[n.ReplSet].Links, out...)
			mu.Unlock()
		}(n)
	}
	wg.Wait()
	var res []mdSetLinks
	for _, s := range sets {
		sort.Strings(s.Members)
		sort.Strings(s.Observers)
		sort.Slice(s.Links, func(i, j int) bool {
			if s.Links[i].From != s.Links[j].From {
				return s.Links[i].From < s.Links[j].From
			}
			return s.Links[i].To < s.Links[j].To
		})
		res = append(res, *s)
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Set < res[j].Set })
	if res == nil {
		res = []mdSetLinks{}
	}
	return res
}

func (a *App) handleMDLinks(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	from, to := mdWindow(r)
	writeJSON(w, http.StatusOK, ws.links(from, to))
}
