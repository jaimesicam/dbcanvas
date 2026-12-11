package main

// logsummary_valkey_stall.go — Valkey readings from the bad-practice lab (lab-vk, 2026-12-11).
//
//   - A Lua script busy for 25 s on a primary: "Slow script detected" once, after 5 s; every
//     other client got BUSY for the rest; the cluster bus was still served, so no failover.
//   - 15,000,000 keys of 1 KB written into a cluster with no maxmemory on a 26 GB Docker VM:
//     memory ran out, the VM stalled, and for half a minute EVERY node marked every other as
//     failing — six "minority partitions" with no network fault anywhere — then the kernel's
//     OOM killer took valkey-2 (a primary), and later valkey-6, which had been promoted in
//     its place and filled up in turn.

import (
	"fmt"
	"sort"
	"strings"
)

const (
	lsLabelVKOOMKilled  = "systemd: killed by the OOM killer"
	lsLabelVKSlowScript = "A script is blocking the server"
)

// lsFindingVKSlowScript — a script that held the server.
func lsFindingVKSlowScript(b *lsBundle) []lsFinding {
	ev := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelVKSlowScript })
	if len(ev) == 0 {
		return nil
	}
	var parts []string
	for _, e := range ev {
		parts = append(parts, fmt.Sprintf("%s at %s", lsNode(b, e.Src), lsVKTime(e.TS)))
	}
	return []lsFinding{{
		ID: "vk-slow-script", Sev: lsSevWarn,
		Title:  "A Lua script blocked the server",
		Detail: "A script ran longer than busy-reply-threshold on " + strings.Join(parts, "; ") + " (UTC; the record is written 5 s into the script, once). For as long as it ran, every other client of that server got BUSY. How long that was is not in the log: Valkey writes nothing when the script ends. Measured: a 25 s script on a cluster primary left this one line, and no failover followed — the node kept answering its peers.",
		Advice: "SCRIPT KILL ends a script that has written nothing; one that has written can only be stopped with SHUTDOWN NOSAVE. Keep scripts short and bounded, and use SCAN-style iteration instead of a loop over a whole keyspace inside one script.",
		At:     ev[0].TS, Sources: lsSrcSet(ev), Events: lsEventNos(ev, 4),
	}}
}

// lsFindingVKHostStall — every node lost every other at the same moment.
func lsFindingVKHostStall(b *lsBundle) []lsFinding {
	sus := lsPick(b, func(e lsEvent) bool {
		return e.Label == "A peer stopped answering" || e.Label == "A node was declared FAILED (quorum reached)"
	})
	if len(sus) < 4 {
		return nil
	}
	nodes := 0
	for _, s := range b.Sources {
		if lsIsValkey(s.Flavour) {
			nodes++
		}
	}
	// The densest 20 s window of suspicion.
	best, bi, bj := 0, 0, 0
	for i := range sus {
		j := i
		for j+1 < len(sus) && sus[j+1].TS-sus[i].TS <= 20 {
			j++
		}
		reporters := map[int]bool{}
		for _, e := range sus[i : j+1] {
			reporters[e.Src] = true
		}
		if len(reporters) > best {
			best, bi, bj = len(reporters), i, j
		}
	}
	if nodes < 3 || best < nodes-1 {
		return nil
	}
	win := sus[bi : bj+1]
	// Each reporter suspected more than one peer: not one node gone, everyone losing everyone.
	per := map[int]map[string]bool{}
	for _, e := range win {
		if per[e.Src] == nil {
			per[e.Src] = map[string]bool{}
		}
		per[e.Src][e.Message] = true
	}
	multi := 0
	for _, m := range per {
		if len(m) >= 2 {
			multi++
		}
	}
	if multi < nodes/2 {
		return nil
	}
	at := win[0].TS
	oom := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelVKOOMKilled && e.TS >= at-30 && e.TS <= at+120 })
	d := fmt.Sprintf("Between %s and %s (UTC) %d of the %d nodes each reported several peers as failing at once. A network partition splits nodes into sides that still see each other; here nobody could see anybody, which is what a stall of the machines they run on looks like — memory exhaustion and swapping, CPU starvation, or a paused VM — not a network fault.", lsVKTime(at), lsVKTime(win[len(win)-1].TS), best, nodes)
	title := "Every node lost sight of every other at once: the hosts stalled"
	sev := lsSevWarn
	if len(oom) > 0 {
		var who []string
		seen := map[int]bool{}
		for _, e := range oom {
			if !seen[e.Src] {
				seen[e.Src] = true
				who = append(who, fmt.Sprintf("%s at %s", lsNode(b, e.Src), lsVKTime(e.TS)))
			}
		}
		sort.Strings(who)
		d += " Then the kernel's OOM killer took " + strings.Join(who, ", ") + ": the machine had run out of memory."
		title = "Memory ran out: every node stalled, then the OOM killer took a server"
		sev = lsSevBad
	}
	cite := append(append([]lsEvent{}, win...), oom...)
	return []lsFinding{{
		ID: "vk-host-stall", Sev: sev, Title: title, Detail: d,
		Advice: "Set maxmemory on every node (and an eviction policy that suits the data), leaving room for the copy-on-write of a fork: a node with no maxmemory grows until the kernel stops it, and with replicas on the same machine every key costs twice. The cluster-down and failover findings around this are its consequences, not separate causes. The kernel's record (dmesg, journalctl -k) says what it killed and how much it held.",
		At:     at, Until: win[len(win)-1].TS, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
	}}
}
