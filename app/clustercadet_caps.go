package main

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// A skill can need features of the nodes' kernel or runtime, or of the pod network
// (clustercadet.Capabilities). DBCanvas probes every node of the linked cluster once, in the
// background, and keeps the answer for a while: a capability counts only when every node has
// it, because a lab's Pod can land on any of them. What the cluster cannot run is never
// offered with a stand-in.

// ccCapsProbe prints one capability per line on a node.
const ccCapsProbe = `[ "$(cat /sys/module/apparmor/parameters/enabled 2>/dev/null)" = Y ] && command -v apparmor_parser >/dev/null 2>&1 && echo kernel.apparmor
[ -r /sys/kernel/btf/vmlinux ] && echo kernel.btf
if ip link add ccwgprobe type wireguard 2>/dev/null; then ip link del ccwgprobe 2>/dev/null; echo kernel.wireguard; fi
exit 0
`

// ccCapsEvery is how long a probe's answer is kept.
const ccCapsEvery = 10 * time.Minute

var ccCaps = struct {
	sync.Mutex
	m map[string]*ccCapsEntry
}{m: map[string]*ccCapsEntry{}}

type ccCapsEntry struct {
	caps    []string
	at      time.Time
	running bool
}

// clusterCadetCapabilities returns the cluster's capabilities and whether they were probed;
// a probe that is missing or old is started in the background.
func (a *App) clusterCadetCapabilities(stackID int64, nodes []clusterCadetNode, cni string) ([]string, bool) {
	if len(nodes) == 0 {
		return nil, false
	}
	var ids []string
	for _, n := range nodes {
		ids = append(ids, n.id)
	}
	key := strings.Join(ids, ",")
	ccCaps.Lock()
	e := ccCaps.m[key]
	if e == nil {
		e = &ccCapsEntry{}
		ccCaps.m[key] = e
	}
	caps, at, running := e.caps, e.at, e.running
	if !running && time.Since(at) > ccCapsEvery {
		e.running = true
		go func() {
			got := a.clusterCadetProbeCaps(nodes)
			ccCaps.Lock()
			e.caps, e.at, e.running = got, time.Now(), false
			ccCaps.Unlock()
		}()
	}
	ccCaps.Unlock()
	if at.IsZero() {
		return nil, false
	}
	out := append([]string(nil), caps...)
	switch cni {
	case "", "calico":
		out = append(out, "cni.calico")
	case "cilium":
		out = append(out, "cni.cilium")
	}
	sort.Strings(out)
	return out, true
}

// clusterCadetProbeCaps runs the probe on every node; a capability is kept when every node
// reports it. gVisor is offered on VM nodes only: in a container node, runsc's sandbox
// would nest in the node's own, which DBCanvas does not support. runtime.vm marks a cluster
// whose nodes all have their own kernel (Falco's eBPF probe needs one it supports).
func (a *App) clusterCadetProbeCaps(nodes []clusterCadetNode) []string {
	count := map[string]int{}
	vms := 0
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, n := range nodes {
		if isLimaID(n.id) {
			vms++
		}
		wg.Add(1)
		go func(n clusterCadetNode) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			out, err := a.ccExec(ctx, n, ccCapsProbe, nil, 20*time.Second)
			if err != nil {
				return
			}
			mu.Lock()
			for _, l := range strings.Fields(out) {
				count[l]++
			}
			mu.Unlock()
		}(n)
	}
	wg.Wait()
	var caps []string
	for c, n := range count {
		if n == len(nodes) {
			caps = append(caps, c)
		}
	}
	if vms == len(nodes) {
		caps = append(caps, "runtime.runsc", "runtime.vm")
	}
	sort.Strings(caps)
	return caps
}
