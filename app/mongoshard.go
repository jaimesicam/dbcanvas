package main

// One shard doing the cluster's work.
//
// A sharded cluster spreads work only as far as its shard keys and its data do. A key
// whose values all land in one chunk, a collection that was never sharded (it lives on its
// primary shard), or queries that all target one range put the load on one shard while
// the others idle. Each shard's own capture looks merely busy; it is the comparison across
// shards that shows it.

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strings"
)

var msOpNames = []string{"query", "insert", "update", "delete", "getmore"}

// mdShardSkew finds stretches where one shard served most of the operations of all of
// them.
func mdShardSkew(ws *mdWorkspace, from, to float64) []fdFinding {
	type shard struct {
		set     string
		members []*mdNode
		ops     []float64 // per bucket, the busiest member (its primary)
		busiest string
	}
	sets := map[string]*shard{}
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.Capture == "" || n.ReplSet == "" || !strings.Contains(n.Role, "shard") {
			continue
		}
		if sets[n.ReplSet] == nil {
			sets[n.ReplSet] = &shard{set: n.ReplSet}
		}
		sets[n.ReplSet].members = append(sets[n.ReplSet].members, n)
	}
	if len(sets) < 2 || to <= from {
		return nil
	}
	const n = 300
	step := (to - from) / n
	totalByMember := map[string]float64{}
	for _, s := range sets {
		s.ops = make([]float64, n)
		for i := range s.ops {
			s.ops[i] = math.NaN()
		}
		for _, m := range s.members {
			c, err := m.capture()
			if err != nil {
				continue
			}
			names := make([]string, len(msOpNames))
			for k, op := range msOpNames {
				names[k] = "serverStatus.opcounters." + op
			}
			_, bk, err := c.buckets(names, from, to, n)
			if err != nil {
				continue
			}
			for i := 0; i < n; i++ {
				sum, any := 0.0, false
				for k := range bk {
					if bk[k].Rate != nil && i < len(bk[k].Rate) && !math.IsNaN(bk[k].Rate[i]) {
						sum += bk[k].Rate[i]
						any = true
					}
				}
				if !any {
					continue
				}
				totalByMember[m.Label] += sum
				if math.IsNaN(s.ops[i]) || sum > s.ops[i] {
					s.ops[i] = sum
				}
			}
		}
		best := -1.0
		for _, m := range s.members {
			if totalByMember[m.Label] > best {
				best, s.busiest = totalByMember[m.Label], m.Label
			}
		}
	}
	total := make([]float64, n)
	for i := range total {
		known := 0
		for _, s := range sets {
			if !math.IsNaN(s.ops[i]) {
				total[i] += s.ops[i]
				known++
			}
		}
		if known < len(sets) {
			total[i] = math.NaN() // a shard without samples: no share can be said
		}
	}
	g := &fg{from: from, to: to, step: step, n: n, t: make([]float64, n)}
	for i := range g.t {
		g.t[i] = from + (float64(i)+0.5)*step
	}
	var names []string
	for k := range sets {
		names = append(names, k)
	}
	sort.Strings(names)
	var out []fdFinding
	for _, name := range names {
		s := sets[name]
		share := make([]float64, n)
		for i := range share {
			share[i] = math.NaN()
			if !math.IsNaN(total[i]) && total[i] >= 100 && !math.IsNaN(s.ops[i]) {
				share[i] = s.ops[i] / total[i]
			} else if !math.IsNaN(total[i]) {
				share[i] = 0
			}
		}
		// One shard of K serving 70% (and more than three times its even share).
		limit := math.Max(0.7, math.Min(0.95, 3.0/float64(len(sets))))
		// A shard that serves nearly everything for hours is one condition, not one per
		// stretch between restarts: gaps of up to a twentieth of the window are bridged.
		tol := math.Max(30, (to-from)/20)
		for _, ep := range g.episodes(share, nil, func(x float64) bool { return x >= limit }, 60, tol) {
			mine, all := fgMean(s.ops, nil, ep.i0, ep.i1+1), fgMean(total, nil, ep.i0, ep.i1+1)
			f := fdFinding{ID: fmt.Sprintf("shard-skew-%s-%d", name, int64(ep.From)), Rule: "shard-skew", Level: "warn", Scope: "cluster", Subject: name, Node: s.busiest,
				Title: fmt.Sprintf("%s served %s of the shards' operations, %s", name, fgPct(ep.Mean), ep.words()),
				Detail: fmt.Sprintf("Of %s operations a second across the %d shards, %s served %s. One shard doing the work of all of them is a shard key whose values land in one chunk, a collection that is not sharded (it lives on its primary shard), or statements that all target one shard's range.",
					fgNum(all), len(sets), name, fgNum(mine)),
				Action: "sh.status() and db.collection.getShardDistribution() say where the data is; Statements of this span on the router and on " + s.busiest + " say which statements went there.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived",
				Evidence: []fdRef{{Label: "operations /s on " + s.busiest, Expr: msOpsExpr(), Unit: "/s"}}}
			if one, more := mdRouterTargets(ws, ep.From, ep.To); one+more >= 20 {
				if more == 0 {
					f.Detail += fmt.Sprintf(" Every one of the %s slow statements the routers logged in this stretch was sent to a single shard.", fgNum(float64(one)))
				} else {
					f.Detail += fmt.Sprintf(" Of the slow statements the routers logged in this stretch, %s went to a single shard and %s to more.", fgNum(float64(one)), fgNum(float64(more)))
				}
			}
			out = append(out, f)
		}
	}
	return out
}

// mdRouterTargets counts the routers' slow-operation lines in [from, to] that went to one
// shard and to more than one.
func mdRouterTargets(ws *mdWorkspace, from, to float64) (one, more int) {
	key := []byte(`"nShards":`)
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.Kind != "mongos" {
			continue
		}
		raw := ws.logRaw(n)
		if raw == nil {
			continue
		}
		for line := range bytes.SplitSeq(mlSlowLines(mlWindow(raw, from, to)), []byte("\n")) {
			k := bytes.Index(line, key)
			if k < 0 {
				continue
			}
			v := 0
			for _, ch := range line[k+len(key):] {
				if ch < '0' || ch > '9' {
					break
				}
				v = v*10 + int(ch-'0')
			}
			switch {
			case v == 1:
				one++
			case v > 1:
				more++
			}
		}
	}
	return one, more
}

// msOpsExpr is the operations a member served a second, as an expression.
func msOpsExpr() string {
	parts := make([]string, len(msOpNames))
	for i, op := range msOpNames {
		parts[i] = "rate(" + fgQ("serverStatus.opcounters."+op) + ")"
	}
	return strings.Join(parts, " + ")
}
