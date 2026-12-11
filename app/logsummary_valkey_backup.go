package main

// logsummary_valkey_backup.go — the snapshots a Valkey server took, read as what they are.
//
// A BGSAVE is a backup, and a backup is not an incident: the reading says that one ran, on
// which node and in which role, who asked for it (the `save` schedule or somebody's BGSAVE),
// and what it cost. Driven on a six-node Valkey 9.1 cluster (lab-vkc, 2026-12-11): BGSAVE
// on a primary, on a replica, on two replicas at once, and on a primary and a replica at
// once. Every one of them looks the same in the log — "Background saving started", "DB
// saved on disk", "Fork CoW for RDB", "terminated with success" — and nothing in any other
// node's log changes while it runs. What tells them apart is the role letter on the line and
// whether a "N changes in M seconds. Saving..." came first.
//
// The schedule has a property worth saying out loud, and the lab showed it: a replica
// applies the same writes as its primary and so trips the same `save` rule at the same
// moment. At 01:30:45 all six nodes forked together, which is every copy of every shard
// paying for a snapshot at once.
//
// What a snapshot costs the primary's clients is the fork itself, and the fork is not
// logged — INFO's latest_fork_usec has it. The log has the duration and the copy-on-write
// memory, and the reading says exactly that.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var lsVKCoWPeak = regexp.MustCompile(`peak (\d+) MB`)
var lsVKSyncedReplica = regexp.MustCompile(`Synchronization with replica (\d+\.\d+\.\d+\.\d+):\d+ succeeded`)
var lsVKNodeIP = regexp.MustCompile(`IP address for this node updated to (\d+\.\d+\.\d+\.\d+)`)

type lsVKSnap struct {
	start      lsEvent
	src        int
	role       string // "primary" | "replica" | ""
	scheduled  bool
	dur        float64 // 0 when the end is not in the log
	peakMB     int
	peakKnown  bool
	failed     bool
	shardOwner int // the source that is this shard's primary, -1 unknown
}

// lsVKShards maps each Valkey source to its shard's primary source, from the primaries'
// "Synchronization with replica IP succeeded" and the replicas' own address lines.
func lsVKShards(b *lsBundle) map[int]int {
	ipSrc := map[string]int{}
	for _, e := range b.Events {
		if m := lsVKNodeIP.FindStringSubmatch(e.Message); m != nil {
			ipSrc[m[1]] = e.Src
		}
	}
	owner := map[int]int{}
	for _, e := range b.Events {
		if m := lsVKSyncedReplica.FindStringSubmatch(e.Message); m != nil {
			if r, ok := ipSrc[m[1]]; ok {
				owner[r] = e.Src
				owner[e.Src] = e.Src
			}
		}
	}
	return owner
}

func lsVKSnapshots(b *lsBundle) []lsVKSnap {
	if !lsHasValkey(b) {
		return nil
	}
	shards := lsVKShards(b)
	vk := map[int]bool{}
	for _, s := range b.Sources {
		vk[s.Idx] = lsIsValkey(s.Flavour)
	}
	bySrc := map[int][]lsEvent{}
	for _, e := range b.Events {
		if vk[e.Src] {
			bySrc[e.Src] = append(bySrc[e.Src], e)
		}
	}
	var out []lsVKSnap
	for src, evs := range bySrc {
		for i, e := range evs {
			if !strings.Contains(e.Message, "Background saving started") {
				continue
			}
			s := lsVKSnap{start: e, src: src, shardOwner: -1}
			switch e.Code {
			case "M":
				s.role = "primary"
			case "S":
				s.role = "replica"
			}
			if o, ok := shards[src]; ok {
				s.shardOwner = o
			}
			// What came just before says who asked: the schedule, a replica's sync (which
			// is a transfer, not a backup, and is reported elsewhere), or nobody — BGSAVE.
			sync := false
			for j := i - 1; j >= 0 && e.TS-evs[j].TS <= 1; j-- {
				if strings.Contains(evs[j].Message, "seconds. Saving...") {
					s.scheduled = true
				}
				if strings.Contains(evs[j].Message, "BGSAVE for SYNC") {
					sync = true
				}
			}
			if sync {
				continue
			}
			done := 0.0
			for j := i + 1; j < len(evs) && evs[j].TS-e.TS <= 3600; j++ {
				m := evs[j].Message
				if done > 0 && evs[j].TS-done > 2 || strings.Contains(m, "Background saving started") {
					break
				}
				if strings.Contains(m, "Fork CoW for RDB") {
					if p := lsVKCoWPeak.FindStringSubmatch(m); p != nil {
						s.peakMB, _ = strconv.Atoi(p[1])
						s.peakKnown = true
					}
				}
				// The child's "DB saved on disk" and the parent's "terminated with success"
				// share a label, and the two can be folded into one event.
				if strings.Contains(m, "DB saved on disk") || strings.Contains(m, "Background saving terminated with success") {
					end := evs[j].TS
					if evs[j].EndTS > end {
						end = evs[j].EndTS
					}
					if end-e.TS > s.dur {
						s.dur = end - e.TS
					}
					done = end
				}
				if evs[j].Sev == lsSevBad && evs[j].Class == lsClassStorage {
					s.failed = true
					s.dur = evs[j].TS - e.TS
					break
				}
			}
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].start.TS < out[j].start.TS })
	return out
}

// lsFindingVKSnapshots — the snapshots in this window: where, who asked, and the cost.
func lsFindingVKSnapshots(b *lsBundle) []lsFinding {
	snaps := lsVKSnapshots(b)
	if len(snaps) == 0 {
		return nil
	}
	desc := func(s lsVKSnap) string {
		who := lsNode(b, s.src)
		if s.role != "" {
			who += " (" + s.role + ")"
		}
		parts := []string{}
		if s.dur > 0 {
			parts = append(parts, lsDur(s.dur))
		}
		if s.peakKnown {
			parts = append(parts, fmt.Sprintf("copy-on-write peak %d MB", s.peakMB))
		}
		if s.failed {
			parts = append(parts, "FAILED")
		}
		if len(parts) == 0 {
			return fmt.Sprintf("%s at %s", who, lsVKTime(s.start.TS))
		}
		return fmt.Sprintf("%s at %s, %s", who, lsVKTime(s.start.TS), strings.Join(parts, ", "))
	}
	var asked, sched []lsVKSnap
	for _, s := range snaps {
		if s.scheduled {
			sched = append(sched, s)
		} else {
			asked = append(asked, s)
		}
	}
	var sb strings.Builder
	if len(asked) > 0 {
		var l []string
		for _, s := range asked {
			l = append(l, desc(s))
		}
		fmt.Fprintf(&sb, "On demand (BGSAVE: nothing in the log asked for it, so a person or a backup tool did; UTC): %s. ", strings.Join(l, "; "))
	}
	if len(sched) > 0 {
		nodes := map[int]bool{}
		replicas := 0
		maxPeak, maxDur := 0, 0.0
		for _, s := range sched {
			nodes[s.src] = true
			if s.role == "replica" {
				replicas++
			}
			if s.peakMB > maxPeak {
				maxPeak = s.peakMB
			}
			if s.dur > maxDur {
				maxDur = s.dur
			}
		}
		fmt.Fprintf(&sb, "By the save schedule (UTC times): %d snapshot(s) on %d node(s), the longest %s, copy-on-write peak up to %d MB. ",
			len(sched), len(nodes), lsDur(maxDur), maxPeak)
		if replicas > 0 {
			sb.WriteString("Replicas apply the same writes as their primary and so trip the same `save` rule: ")
			// Moments when a whole shard forked together.
			together := lsVKTogether(sched, 2)
			if len(together) > 0 {
				sb.WriteString(fmt.Sprintf("at %s every copy of a shard was snapshotting at once. ", strings.Join(together, ", ")))
			} else {
				sb.WriteString("their snapshots run beside the primary's. ")
			}
		}
	}
	// Overlaps among the on-demand ones: two at once, and a primary with its own replica.
	var overlaps []string
	for i := 0; i < len(asked); i++ {
		for j := i + 1; j < len(asked); j++ {
			a, c := asked[i], asked[j]
			if c.start.TS-a.start.TS > 5 || a.src == c.src {
				continue
			}
			same := a.shardOwner >= 0 && a.shardOwner == c.shardOwner
			known := a.shardOwner >= 0 && c.shardOwner >= 0
			what := "two at once"
			switch {
			case a.role == "replica" && c.role == "replica" && same:
				what = "both replicas of one shard at once"
			case a.role == "replica" && c.role == "replica" && known:
				what = "two replicas at once, of different shards"
			case a.role == "replica" && c.role == "replica":
				what = "two replicas at once"
			case a.role != c.role && same:
				what = "a primary and its own replica at once: no copy of that shard was free of a fork"
			case a.role != c.role && known:
				what = "a primary and a replica of another shard at once"
			case a.role != c.role:
				what = "a primary and a replica at once (which shard each serves is not in this window)"
			}
			overlaps = append(overlaps, fmt.Sprintf("%s and %s at %s, %s", lsNode(b, a.src), lsNode(b, c.src), lsVKTime(a.start.TS), what))
		}
	}
	if len(overlaps) > 0 {
		fmt.Fprintf(&sb, "Overlapping: %s. ", strings.Join(overlaps, "; "))
	}
	onPrimary := false
	for _, s := range asked {
		if s.role == "primary" {
			onPrimary = true
		}
	}
	// Whether anything else happened while one ran, so the reading does not claim a quiet
	// cluster it has not checked.
	var during []lsEvent
	for _, sn := range snaps {
		hi := sn.start.TS + sn.dur + 1
		for _, e := range b.Events {
			if e.Src != sn.src && e.TS >= sn.start.TS && e.TS <= hi &&
				(e.Sev == lsSevWarn || e.Sev == lsSevBad) && e.Class != lsClassStorage {
				during = append(during, e)
			}
		}
	}
	if len(during) == 0 {
		sb.WriteString("A snapshot is a backup, not a fault: no other node logged a warning or an error while any of these ran.")
	} else {
		e := during[0]
		fmt.Fprintf(&sb, "A snapshot is a backup, not a fault, but %d warning(s) were logged elsewhere while one ran — the first, %s on %s at %s — and whether that is the fork's doing or a coincidence the log cannot say.",
			len(during), e.Label, lsNode(b, e.Src), lsVKTime(e.TS))
	}
	adv := "What a snapshot costs clients is the fork, and the fork's length is not in the log — INFO persistence's latest_fork_usec has it, and it grows with the dataset (roughly 10–20 ms per GB on a VM). Copy-on-write memory is the other cost: the peak is what the host needed on top of the dataset while the save ran."
	if onPrimary {
		adv += " A backup taken on a primary stalls that shard's writes for the fork; taking it on a replica moves the stall to a node clients write nothing to."
	}
	if len(sched) > 0 {
		adv += " If backups are taken on demand anyway, the `save` schedule on the primaries is a second, unplanned set of forks — `save \"\"` on the primaries and snapshots on a replica is the usual split."
	}
	var cite []lsEvent
	for _, s := range snaps {
		cite = append(cite, s.start)
	}
	title := fmt.Sprintf("%d snapshot(s) taken", len(snaps))
	if len(asked) > 0 && len(sched) > 0 {
		title = fmt.Sprintf("%d snapshot(s) taken: %d on demand, %d by the save schedule", len(snaps), len(asked), len(sched))
	} else if len(asked) > 0 {
		title = fmt.Sprintf("%d snapshot(s) taken on demand (BGSAVE)", len(asked))
	} else {
		title = fmt.Sprintf("%d snapshot(s) taken by the save schedule", len(sched))
	}
	return []lsFinding{{
		ID: "vk-snapshots", Sev: lsSevInfo, Title: title,
		Detail: strings.TrimSpace(sb.String()), Advice: adv,
		At: snaps[0].start.TS, Until: snaps[len(snaps)-1].start.TS + snaps[len(snaps)-1].dur,
		Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
	}}
}

// lsVKTogether lists the moments (clock times) when at least min sources of one shard
// started a snapshot within a second of each other.
func lsVKTogether(snaps []lsVKSnap, min int) []string {
	var out []string
	seen := map[string]bool{}
	for i := range snaps {
		n := map[int]bool{snaps[i].src: true}
		for j := range snaps {
			if j != i && snaps[i].shardOwner >= 0 && snaps[j].shardOwner == snaps[i].shardOwner &&
				snaps[j].start.TS-snaps[i].start.TS >= -1 && snaps[j].start.TS-snaps[i].start.TS <= 1 {
				n[snaps[j].src] = true
			}
		}
		if len(n) >= min {
			c := lsVKTime(snaps[i].start.TS)
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	if len(out) > 3 {
		out = append(out[:3], "…")
	}
	return out
}

// lsVKTime is a time of day, for lists whose date the finding already carries.
func lsVKTime(ts float64) string {
	return time.Unix(int64(ts), 0).UTC().Format("15:04:05")
}

// lsFindingVKAOFRewrites — AOF rewrites, read like snapshots: a fork that writes the dataset
// out, either because AOF grew past auto-aof-rewrite-percentage or because somebody asked
// (BGREWRITEAOF, or CONFIG SET appendonly yes). Measured on a six-node Valkey 9.1 cluster
// (lab-vkx, 2026-12-11): on a primary, on its replica, on two replicas at once and on a
// primary with its own replica, each took about half a second on 200 MB with 2–9 MB of
// copy-on-write; and a 10 GB load set off automatic rewrites every few seconds.
func lsFindingVKAOFRewrites(b *lsBundle) []lsFinding {
	if !lsHasValkey(b) {
		return nil
	}
	shards := lsVKShards(b)
	type rw struct {
		start      lsEvent
		role       string
		auto       bool
		dur        float64
		peak       int
		failed     bool
		shardOwner int
	}
	var all []rw
	bySrc := map[int][]lsEvent{}
	for _, e := range b.Events {
		if lsIsValkey(b.Sources[e.Src].Flavour) {
			bySrc[e.Src] = append(bySrc[e.Src], e)
		}
	}
	for src, evs := range bySrc {
		for i, e := range evs {
			if !strings.Contains(e.Message, "Background append only file rewriting started") {
				continue
			}
			r := rw{start: e, shardOwner: -1}
			if o, ok := shards[src]; ok {
				r.shardOwner = o
			}
			switch e.Code {
			case "M":
				r.role = "primary"
			case "S":
				r.role = "replica"
			}
			for j := i - 1; j >= 0 && e.TS-evs[j].TS <= 1; j-- {
				if strings.Contains(evs[j].Message, "Starting automatic rewriting of AOF") {
					r.auto = true
				}
			}
			for j := i + 1; j < len(evs) && evs[j].TS-e.TS <= 3600; j++ {
				m := evs[j].Message
				if strings.Contains(m, "Background append only file rewriting started") {
					break
				}
				if strings.Contains(m, "Fork CoW for AOF rewrite") {
					if p := lsVKCoWPeak.FindStringSubmatch(m); p != nil {
						r.peak, _ = strconv.Atoi(p[1])
					}
				}
				if strings.Contains(m, "Background AOF rewrite finished successfully") {
					r.dur = evs[j].TS - e.TS
					break
				}
				if strings.Contains(m, "Background AOF rewrite terminated with error") {
					r.failed, r.dur = true, evs[j].TS-e.TS
					break
				}
			}
			all = append(all, r)
		}
	}
	if len(all) == 0 {
		return nil
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].start.TS < all[j].start.TS })
	var asked, auto []rw
	for _, r := range all {
		if r.auto {
			auto = append(auto, r)
		} else {
			asked = append(asked, r)
		}
	}
	desc := func(r rw) string {
		s := fmt.Sprintf("%s", lsNode(b, r.start.Src))
		if r.role != "" {
			s += " (" + r.role + ")"
		}
		s += " at " + lsVKTime(r.start.TS)
		if r.dur > 0 {
			s += ", " + lsDur(r.dur)
		}
		if r.peak > 0 {
			s += fmt.Sprintf(", copy-on-write peak %d MB", r.peak)
		}
		if r.failed {
			s += ", FAILED"
		}
		return s
	}
	var sb strings.Builder
	if len(asked) > 0 {
		var l []string
		for _, r := range asked {
			l = append(l, desc(r))
		}
		fmt.Fprintf(&sb, "Asked for (BGREWRITEAOF, or AOF switched on; UTC): %s. ", strings.Join(l, "; "))
		var over []string
		for i := 0; i < len(asked); i++ {
			for j := i + 1; j < len(asked); j++ {
				a, c := asked[i], asked[j]
				if c.start.TS-a.start.TS > 5 || a.start.Src == c.start.Src {
					continue
				}
				same := a.shardOwner >= 0 && a.shardOwner == c.shardOwner
				known := a.shardOwner >= 0 && c.shardOwner >= 0
				what := "two at once"
				switch {
				case a.role == "replica" && c.role == "replica" && known && !same:
					what = "two replicas at once, of different shards"
				case a.role == "replica" && c.role == "replica":
					what = "two replicas at once"
				case a.role != c.role && same:
					what = "a primary and its own replica at once"
				case a.role != c.role && known:
					what = "a primary and a replica of another shard at once"
				case a.role != c.role:
					what = "a primary and a replica at once (which shard each serves is not in this window)"
				}
				over = append(over, fmt.Sprintf("%s and %s, %s", lsNode(b, a.start.Src), lsNode(b, c.start.Src), what))
			}
		}
		if len(over) > 0 {
			fmt.Fprintf(&sb, "Overlapping: %s. ", strings.Join(over, "; "))
		}
	}
	if len(auto) > 0 {
		nodes := map[int]bool{}
		peak := 0
		for _, r := range auto {
			nodes[r.start.Src] = true
			if r.peak > peak {
				peak = r.peak
			}
		}
		fmt.Fprintf(&sb, "Automatic (the AOF had grown past auto-aof-rewrite-percentage): %d on %d node(s), from %s to %s, copy-on-write peak up to %d MB — a bulk load rewrites the AOF again and again, each one a fork. ",
			len(auto), len(nodes), lsVKTime(auto[0].start.TS), lsVKTime(auto[len(auto)-1].start.TS), peak)
	}
	var cite []lsEvent
	for _, r := range all {
		cite = append(cite, r.start)
	}
	title := fmt.Sprintf("%d AOF rewrite(s)", len(all))
	if len(asked) > 0 && len(auto) > 0 {
		title = fmt.Sprintf("%d AOF rewrite(s): %d asked for, %d automatic", len(all), len(asked), len(auto))
	}
	return []lsFinding{{
		ID: "vk-aof-rewrites", Sev: lsSevInfo, Title: title,
		Detail: strings.TrimSpace(sb.String()) + " An AOF rewrite is a fork like a snapshot: a backup's cost, not a fault.",
		Advice: "Its cost is the fork (latest_fork_usec in INFO) and the copy-on-write memory while it runs. A node with a memory limit needs room above the dataset for that: a node at its limit is killed by the OOM killer during exactly these forks.",
		At:     all[0].start.TS, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
	}}
}
