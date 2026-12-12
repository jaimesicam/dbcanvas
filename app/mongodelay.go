package main

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
)

// A replica set's configuration as its log records it each time one comes into use.
type mdSetConfig struct {
	T       float64
	Set     string
	Members []mdSetMember
}

type mdSetMember struct {
	ID    int
	Host  string
	Delay float64
	Votes int
}

// mdConfigs reads every "New replica set config in use" line (id 21392) of the workspace's
// logs, oldest first. Every member logs the same configuration; the first sighting of each
// version is kept.
func mdConfigs(ws *mdWorkspace) []mdSetConfig {
	var out []mdSetConfig
	seen := map[string]bool{}
	for i := range ws.Nodes {
		raw := ws.logRaw(&ws.Nodes[i])
		for p := 0; raw != nil; {
			k := bytes.Index(raw[p:], []byte(`"id":21392,`))
			if k < 0 {
				break
			}
			s := bytes.LastIndexByte(raw[:p+k], '\n') + 1
			e := bytes.IndexByte(raw[p+k:], '\n')
			if e < 0 {
				e = len(raw) - p - k
			}
			line := raw[s : p+k+e]
			p = p + k + e
			var l struct {
				Attr struct {
					Config struct {
						ID      string `json:"_id"`
						Version int    `json:"version"`
						Term    int    `json:"term"`
						Members []struct {
							ID         int      `json:"_id"`
							Host       string   `json:"host"`
							Delay      *float64 `json:"secondaryDelaySecs"`
							SlaveDelay *float64 `json:"slaveDelay"`
							Votes      *int     `json:"votes"`
						} `json:"members"`
					} `json:"config"`
				} `json:"attr"`
			}
			if json.Unmarshal(line, &l) != nil || l.Attr.Config.ID == "" {
				continue
			}
			c := l.Attr.Config
			key := c.ID + "/" + strconv.Itoa(c.Version) + "/" + strconv.Itoa(c.Term)
			if seen[key] {
				continue
			}
			seen[key] = true
			sc := mdSetConfig{T: mlLineTime(line), Set: c.ID}
			for _, m := range c.Members {
				mm := mdSetMember{ID: m.ID, Host: m.Host, Votes: 1}
				if m.Delay != nil {
					mm.Delay = *m.Delay
				} else if m.SlaveDelay != nil {
					mm.Delay = *m.SlaveDelay
				}
				if m.Votes != nil {
					mm.Votes = *m.Votes
				}
				sc.Members = append(sc.Members, mm)
			}
			out = append(out, sc)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].T < out[b].T })
	return out
}

// mdConfigAt is the configuration of a set in force at t: the newest that came into use by
// then (with a few seconds' grace for a finding that begins with the change).
func mdConfigAt(cs []mdSetConfig, set string, t float64) *mdSetConfig {
	var best *mdSetConfig
	for i := range cs {
		if cs[i].Set == set && cs[i].T <= t+10 {
			best = &cs[i]
		}
	}
	return best
}

// mdMemberIs says whether a configuration's member is the one a finding calls name: by its
// host, or by "member <_id>" when the member's name was not known.
func mdMemberIs(m mdSetMember, name string) bool {
	if name == "" {
		return false
	}
	if name == "member "+strconv.Itoa(m.ID) || m.Host == name {
		return true
	}
	return strings.HasPrefix(m.Host, name+".") || strings.HasPrefix(m.Host, name+":")
}

// mdDelayed reads lag against the members' configured delay. A delayed member runs behind
// by design: its lag is a note, not a fault. Delayed members still vote, and when they hold a
// majority of the votes, majority writes wait for the delay: that is the configuration's
// doing, and the commit-point finding says so.
func mdDelayed(ws *mdWorkspace, fs []fdFinding) []fdFinding {
	cs := mdConfigs(ws)
	if len(cs) == 0 {
		return fs
	}
	asConfigured := map[string]bool{} // lag findings that are a delayed member's design
	byConfig := map[string]string{}   // set -> its commit-lag finding put down to the configuration
	setOf := map[string]string{}
	for _, n := range ws.Nodes {
		setOf[n.Label] = n.ReplSet
	}
	for i := range fs {
		f := &fs[i]
		set := setOf[f.Node]
		if f.Rule == "commit-lag" && f.Subject != "" {
			set = f.Subject
		}
		if set == "" {
			continue
		}
		// The configuration in force for most of the finding: a member that was catching up when
		// its delay was set reads as one episode from its first sighting.
		c := mdConfigAt(cs, set, (f.From+f.To)/2)
		if c == nil {
			continue
		}
		switch f.Rule {
		case "lag":
			for _, m := range c.Members {
				if m.Delay <= 0 || !mdMemberIs(m, f.Subject) || (f.Peak > 0 && f.Peak > m.Delay+30) {
					continue
				}
				d := fgDur(m.Delay)
				f.Level = "info"
				f.Title = strings.Replace(f.Title, " fell ", " ran ", 1)
				if k := strings.Index(f.Title, " behind"); k >= 0 {
					f.Title = f.Title[:k+7] + " as configured (a delayed member, " + d + ")" + f.Title[k+7:]
				}
				f.Detail = "The set's configuration in force from " + fgClock(c.T) + " (its log: \"New replica set config in use\") makes " + f.Subject + " a delayed member, secondaryDelaySecs " + fgNum(m.Delay) + ": it applies each write " + d + " after it was made. That lag is its purpose, not a fault; reads from it are that stale by design."
				f.Action = "Nothing to do for the member itself. A delayed member still votes: when delayed members hold a majority of the votes, writes with w:majority wait for the delay."
				f.Confidence = "measured"
				asConfigured[f.ID] = true
				f.Cause = "" // a member's configured delay is nothing else's doing
				break
			}
		case "commit-lag":
			votes, delayed, minDelay := 0, 0, math.Inf(1)
			for _, m := range c.Members {
				votes += m.Votes
				if m.Delay > 0 && m.Votes > 0 {
					delayed += m.Votes
					minDelay = math.Min(minDelay, m.Delay)
				}
			}
			if delayed == 0 || votes-delayed > votes/2 {
				continue
			}
			f.Detail += " The configuration in force from " + fgClock(c.T) + " gives delayed members " + strconv.Itoa(delayed) + " of the " + strconv.Itoa(votes) + " votes, so no majority can acknowledge a write until a delayed member applies it, " + fgDur(minDelay) + " later: majority writes wait for the delay by configuration."
			f.Action = "Give the delayed members votes: 0, or add members that are not delayed, so that a majority can acknowledge without them; a delayed member should be one of the minority of votes."
			f.Confidence = "measured"
			// The configuration is the cause, not the delayed members' lag (which is theirs by
			// design and is not raised to this finding's level).
			f.Cause = ""
			byConfig[set] = f.ID
			f.Title = strings.Replace(f.Title, "Majority writes waited:", "Majority writes waited for delayed members, by configuration:", 1)
		}
	}
	// What was placed under a delayed member's lag goes under the configuration's
	// commit-lag finding when there is one, and stands on its own otherwise.
	for i := range fs {
		if !asConfigured[fs[i].Cause] {
			continue
		}
		fs[i].Cause = ""
		for _, n := range ws.Nodes {
			if n.Label == fs[i].Node && byConfig[n.ReplSet] != "" && byConfig[n.ReplSet] != fs[i].ID {
				fs[i].Cause = byConfig[n.ReplSet]
			}
		}
	}
	// One delayed member seen by several members is one finding.
	redirect := map[string]string{}
	var out []fdFinding
	for i := range fs {
		f := &fs[i]
		if asConfigured[f.ID] {
			dup := -1
			for j := range out {
				o := &out[j]
				if asConfigured[o.ID] && o.Subject == f.Subject && mdOverlap(o, f, 30) {
					dup = j
					break
				}
			}
			if dup >= 0 {
				o := &out[dup]
				for _, w := range append([]string{f.Node}, f.Witnesses...) {
					if w != o.Node && !mlHas(o.Witnesses, w) {
						o.Witnesses = append(o.Witnesses, w)
					}
				}
				o.From, o.To = math.Min(o.From, f.From), math.Max(o.To, f.To)
				redirect[f.ID] = o.ID
				continue
			}
		}
		out = append(out, *f)
	}
	for i := range out {
		if to, ok := redirect[out[i].Cause]; ok {
			out[i].Cause = to
		}
	}
	return out
}
