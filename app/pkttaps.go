package main

// pkttaps.go — capturing on several nodes at once.
//
// A capture has one or more taps. A tap is one place frames were recorded: a node's
// stack interface with a BPF filter, or an uploaded file. Today's single-node capture is
// a capture with one tap, and stays exactly what it was (same filter, same decode, same
// numbering); everything below only adds to it.
//
// What a tap needs from a node is a container to run tcpdump in and the ports to listen
// on. A database node has its own ports and roles (pktTargetRoles). Any other node — a
// client, the Intranet, a Samba DC, a proxy — has the well-known ports of every protocol
// the decoder reads, because that is what passes through it: a client connects out to
// them, a directory answers on them. In a capture of several taps, every tap also gets
// those ports, so the server's own calls to its directory, its DNS and its peers are in
// it too: that is the point of tapping a path.

import (
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Roles a tap can decode beyond the database engines' own. pktRoleTCP is a connection
// on a port nobody declared; pktRoleDNS is DNS over TCP, which is named but not decoded
// (DNS over UDP is decoded wherever it appears, see pktnet.go).
const (
	pktRoleTCP = "tcp"
	pktRoleDNS = "dns"
)

// pktMaxTaps bounds a capture. Each tap is a tcpdump on a node and a decode in memory;
// eight covers a client, a proxy, three cluster members, a directory, DNS and one more.
const pktMaxTaps = 8

// pktTap is one place a capture recorded frames.
type pktTap struct {
	ID       string         `json:"id"` // t1, t2…
	Label    string         `json:"label"`
	Source   string         `json:"source"` // node | upload
	StackID  int64          `json:"stackId,omitempty"`
	Stack    string         `json:"stackName,omitempty"`
	NodeID   string         `json:"nodeId,omitempty"`
	NodeType string         `json:"nodeType,omitempty"`
	Engine   string         `json:"engine,omitempty"` // the database protocol of its own server port, "" for none
	Port     int            `json:"port,omitempty"`
	Ports    map[int]string `json:"ports,omitempty"`
	Iface    string         `json:"iface,omitempty"`
	Command  string         `json:"command,omitempty"`
	Filter   string         `json:"filter,omitempty"`
	VM       bool           `json:"vm,omitempty"`
	// Addresses are the tap's own IP addresses: a frame from one of them was sent by
	// this host, a frame to one of them was received by it.
	Addresses []string `json:"addresses,omitempty"`

	State         string    `json:"state"` // starting | capturing | decoding | ready | error | skipped
	Error         string    `json:"error,omitempty"`
	Bytes         int64     `json:"bytes"`
	NodePackets   int       `json:"nodePackets"`
	KernelDropped int       `json:"kernelDropped"`
	SizeCapped    bool      `json:"sizeCapped,omitempty"`
	ListeningAt   float64   `json:"listeningAt,omitempty"` // epoch seconds: tcpdump confirmed running
	Packets       int       `json:"packets"`               // frames decoded
	FirstTS       float64   `json:"firstTs,omitempty"`
	LastTS        float64   `json:"lastTs,omitempty"`
	Clock         pktClock  `json:"clock"`
	Peers         []pktPeer `json:"peers,omitempty"`
	Role          string    `json:"role,omitempty"` // its part in a path: client, server, directory… (pktpath.go)

	containerID string
	toward      string // listen on the interface that leads to this address (pktpod.go)
	helper      string // the container tcpdump runs in, when the node cannot run it
	req         pktCapRequest
	raw         []byte
	decoded     *pktDecoded
	liveRaw     []byte             // the file as read so far while the capture runs (pktlive.go)
	ring        []pktRingSliceData // a flight recorder's slices kept (pktrecorder.go)
	ringOpen    string             // the provisional copy of the newest slice kept: "<start>:<size>" (pktRingTake)
}

// pktTapSpec is one tap as the browser asks for it.
type pktTapSpec struct {
	StackID  int64  `json:"stackId"`
	NodeID   string `json:"nodeId"`
	Iface    string `json:"iface"`
	Filter   string `json:"filter"`
	AllPorts bool   `json:"allPorts"`
	// PathFilter is a path's computed filter (pktpath.go): it replaces the port terms,
	// and Filter is ANDed onto it. Role is the tap's part in the path (client, server…).
	PathFilter string `json:"pathFilter,omitempty"`
	Role       string `json:"role,omitempty"`
	// Toward is a pod's address: the tap listens on the interface that leads to it (pktpod.go).
	Toward string `json:"toward,omitempty"`
}

// pktKnownPortRoles is every port whose protocol the decoder reads, with that protocol.
// It is what a tap on a node with no database of its own listens to, and what a tap in
// a capture of several nodes adds to its node's own ports.
func pktKnownPortRoles() map[int]string {
	return map[int]string{
		3306: pktRoleMySQL, 6033: pktRoleMySQL, 6032: pktRoleMySQL, // MySQL, ProxySQL client and admin
		4567: pktRoleGaleraGCS, 4568: pktRoleGaleraIST, 4444: pktRoleGaleraSST,
		5432: pktRolePostgres, 6432: pktRolePostgres, 6133: pktRolePostgres, // PostgreSQL, PgBouncer, ProxySQL
		8008: pktRolePatroniREST, 2379: pktRoleEtcdClient, 2380: pktRoleEtcdPeer,
		27017: pktRoleMongo,
		6379:  pktRoleValkey, 16379: pktRoleValkeyBus, 26379: pktRoleSentinel,
		389: pktRoleLDAP, 3268: pktRoleLDAP, 636: pktRoleLDAPS, 3269: pktRoleLDAPS,
		88: pktRoleKerberos, 464: pktRoleKpasswd,
		53:   pktRoleDNS,
		9200: pktRoleMySQLCheck, // clustercheck / HAProxy httpchk on a MySQL node
	}
}

// pktDBEngineOf maps a node type to the database protocol on its own server port, or ""
// for a node that is not a database server.
func pktDBEngineOf(typ string) string {
	if e := engineForType(typ); e != "" {
		return e
	}
	switch typ {
	case "valkey", "valkeycluster":
		return pktEngineValkey
	}
	return ""
}

// pktTapTarget resolves any running node to what a tap needs: its container, label,
// type, its own server engine and port (if it is a database), and the roles of the ports
// to listen on. withKnown adds the well-known ports of every protocol (a path capture).
func (a *App) pktTapTarget(stackID int64, target string, withKnown bool) (*pktTap, error) {
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return nil, fmt.Errorf("stack %d not found", stackID)
	}
	t := &pktTap{Source: "node", StackID: stackID, Stack: st.Name, NodeID: target, State: "starting"}
	// A database node, an All-in-One instance or a proxy target: today's resolution,
	// unchanged, so a one-node capture of a database listens exactly where it did.
	if engine, cid, label, _, _, port, err := a.pktResolveTarget(stackID, target); err == nil {
		roles, nodeType := a.pktTargetRoles(stackID, target, port, engine)
		t.Engine, t.containerID, t.Label, t.Port, t.Ports, t.NodeType = engine, cid, label, port, roles, nodeType
	} else {
		nodeID, inst := aioSplitTarget(target)
		if inst != "" {
			return nil, err
		}
		dep, e := a.store.GetDeployment(stackID, nodeID)
		if e != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			return nil, fmt.Errorf("node %s is not running", nodeID)
		}
		t.containerID, t.Label = dep.ContainerID, nodeID
		for _, n := range buildDoc(st).Nodes {
			if n.ID == nodeID {
				t.Label, t.NodeType = n.Label, n.Type
			}
		}
		// Not a database server: it listens to what passes through it.
		t.Ports = pktKnownPortRoles()
	}
	if withKnown {
		for port, role := range pktKnownPortRoles() {
			if _, ok := t.Ports[port]; !ok {
				t.Ports[port] = role
			}
		}
	}
	t.VM = isLimaID(t.containerID)
	return t, nil
}

// handlePktTaps lists every running node of every stack, database or not: what a tap
// can be put on.
func (a *App) handlePktTaps(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	type tapTarget struct {
		StackID   int64  `json:"stackId"`
		StackName string `json:"stackName"`
		NodeID    string `json:"nodeId"`
		Label     string `json:"label"`
		Type      string `json:"type"`
		Engine    string `json:"engine,omitempty"`
		Port      int    `json:"port,omitempty"`
		VM        bool   `json:"vm,omitempty"`
		Database  bool   `json:"database"`
	}
	out := []tapTarget{}
	// The database targets first, as the Packets page has always listed them: their
	// labels and ports are the ones a capture of them uses (an All-in-One instance is a
	// target of its own).
	seen := map[string]bool{}
	for _, t := range a.listPktTargets() {
		out = append(out, tapTarget{StackID: t.StackID, StackName: t.StackName, NodeID: t.NodeID, Label: t.Label,
			Type: t.Type, Engine: t.Engine, Port: t.Port, Database: true})
		seen[fmt.Sprintf("%d/%s", t.StackID, t.NodeID)] = true
	}
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		for _, n := range buildDoc(st).Nodes {
			if seen[fmt.Sprintf("%d/%s", st.ID, n.ID)] || n.Type == "aio" {
				continue
			}
			dep, err := a.store.GetDeployment(st.ID, n.ID)
			if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
				continue
			}
			out = append(out, tapTarget{StackID: st.ID, StackName: st.Name, NodeID: n.ID, Label: n.Label,
				Type: n.Type, Engine: pktDBEngineOf(n.Type), VM: isLimaID(dep.ContainerID)})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// pktStackHosts maps every running node's stack address to the node, for the stacks a
// capture touches, so "10.112.1.2" reads as intranet-01.
func (a *App) pktStackHosts(ctx context.Context, stackIDs []int64) map[string]pktHost {
	out := map[string]pktHost{}
	for _, id := range stackIDs {
		st, err := a.store.GetStack(id)
		if err != nil {
			continue
		}
		labels, types := map[string]string{}, map[string]string{}
		for _, n := range buildDoc(st).Nodes {
			labels[n.ID], types[n.ID] = n.Label, n.Type
		}
		deps, err := a.store.ListDeployments(id)
		if err != nil {
			continue
		}
		for _, dep := range deps {
			if dep.State != DeployRunning || dep.ContainerID == "" {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			ip, err := a.dialEngine(id, dep.ContainerID).ContainerIP(cctx, dep.ContainerID, networkName(id))
			cancel()
			if err != nil || ip == "" {
				continue
			}
			name := labels[dep.NodeID]
			if name == "" {
				name = dep.NodeID
			}
			out[ip] = pktHost{IP: ip, Name: name, StackID: id, NodeID: dep.NodeID, Type: types[dep.NodeID]}
		}
	}
	return out
}

// pktStartTaps starts tcpdump on every tap, in parallel, and reports the first failure.
// A tap that failed is marked; the caller decides whether to go on without it.
//
// It runs in two rounds. Installing tcpdump can take a node half a minute while another
// already has it, and each tap's duration runs from its own start; started in one round,
// the quick taps would be finished before the slow one was listening. So every node gets
// tcpdump first, and only then do all the captures start, within a second of each other.
func (a *App) pktStartTaps(ctx context.Context, c *pktCapture) {
	var wg sync.WaitGroup
	for _, t := range c.Taps {
		wg.Add(1)
		go func(t *pktTap) {
			defer wg.Done()
			if err := a.pktPrepareTap(ctx, t); err != nil {
				c.mu.Lock()
				t.State, t.Error = "error", err.Error()
				c.mu.Unlock()
				return
			}
			if err := a.pktEnsureTcpdump(ctx, t.containerID); err != nil {
				c.mu.Lock()
				t.State, t.Error = "error", "tcpdump: "+err.Error()
				c.mu.Unlock()
			}
		}(t)
	}
	wg.Wait()
	for i, t := range c.Taps {
		if t.State == "error" {
			continue
		}
		wg.Add(1)
		go func(i int, t *pktTap) {
			defer wg.Done()
			tapID := fmt.Sprintf("%s-%s", c.ID, t.ID)
			cmdLine, iface, err := a.pktStartCapture(ctx, t.containerID, tapID, t.req)
			c.mu.Lock()
			defer c.mu.Unlock()
			if err != nil {
				t.State, t.Error = "error", err.Error()
				return
			}
			t.Command, t.Iface, t.Filter = cmdLine, iface, pktBPF(t.req)
			t.State, t.ListeningAt = "capturing", float64(time.Now().UnixNano())/1e9
		}(i, t)
	}
	wg.Wait()
}

// pktRunTaps polls every tap until one of them ends (its duration, packet ceiling or
// size budget) or the capture is stopped, then stops them all together, reads each file
// back, decodes each, and merges them.
func (a *App) pktRunTaps(ctx context.Context, cancel context.CancelFunc, c *pktCapture) {
	defer cancel()
	defer a.pktDropHelpers(ctx, c)
	// Every tap is listening: the action's traffic is in the capture (pktaction.go).
	go a.pktRunAction(ctx, c)
	seconds := 0
	for _, t := range c.Taps {
		if t.req.Seconds > seconds {
			seconds = t.req.Seconds
		}
	}
	deadline := time.Now().Add(time.Duration(seconds)*time.Second + 30*time.Second)
	live := func() []*pktTap {
		c.mu.Lock()
		defer c.mu.Unlock()
		var out []*pktTap
		for _, t := range c.Taps {
			if t.State == "capturing" {
				out = append(out, t)
			}
		}
		return out
	}
	hosts := a.pktStackHosts(ctx, c.stackIDs())
	lastLive := time.Now()
poll:
	for {
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
		ended := false
		for _, t := range live() {
			stat, err := a.pktPollCapture(context.WithoutCancel(ctx), t.containerID, c.ID+"-"+t.ID)
			if err != nil {
				continue
			}
			c.mu.Lock()
			t.Bytes, t.NodePackets, t.KernelDropped = stat.Bytes, stat.Packets, stat.KernelDropped
			c.mu.Unlock()
			if stat.Bytes >= pktMaxCapBytes/int64(len(c.Taps)) {
				c.mu.Lock()
				t.SizeCapped, c.SizeCapped = true, true
				c.mu.Unlock()
				ended = true
			}
			if !stat.Running {
				ended = true
			}
		}
		c.refreshTotals()
		if ended || time.Now().After(deadline) || ctx.Err() != nil {
			break poll
		}
		if c.ring != nil {
			if time.Since(lastLive) >= pktRingPollGap {
				done := a.pktRingPoll(context.WithoutCancel(ctx), c, hosts)
				lastLive = time.Now()
				if done {
					break poll
				}
			}
		} else if time.Since(lastLive) >= pktLiveEvery {
			a.pktLiveUpdate(context.WithoutCancel(ctx), c, hosts)
			lastLive = time.Now()
		}
	}

	fetchCtx, fcancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer fcancel()
	c.mu.Lock()
	if c.State == "capturing" {
		c.State = "decoding"
	}
	c.mu.Unlock()

	taps := live()
	var wg sync.WaitGroup
	for _, t := range taps {
		wg.Add(1)
		go func(t *pktTap) {
			defer wg.Done()
			id := c.ID + "-" + t.ID
			a.pktStopCapture(fetchCtx, t.containerID, id)
			c.mu.Lock()
			t.State = "decoding"
			c.mu.Unlock()
			var buf []byte
			var err error
			if c.ring != nil {
				buf, err = a.pktRingFinish(fetchCtx, c, t, id)
			} else {
				buf, err = a.pktFetchCapture(fetchCtx, t.containerID, id)
			}
			if err != nil {
				c.mu.Lock()
				t.State, t.Error = "error", err.Error()
				c.mu.Unlock()
				return
			}
			d, err := pktDecode(buf, pktDecodeOpts{ServerPort: t.Port, PortRoles: t.Ports, Engine: t.Engine, NoDefault: t.Engine == ""})
			c.mu.Lock()
			defer c.mu.Unlock()
			if err != nil {
				t.State, t.Error = "error", err.Error()
				return
			}
			t.raw, t.decoded, t.State = buf, d, "ready"
		}(t)
	}
	wg.Wait()
	c.finishTaps(hosts)
}

// refreshTotals sums the taps' live counters into the capture's own, which the page has
// always shown while a capture runs.
func (c *pktCapture) refreshTotals() {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b int64
	n, k := 0, 0
	for _, t := range c.Taps {
		b, n, k = b+t.Bytes, n+t.NodePackets, k+t.KernelDropped
	}
	c.Bytes, c.NodePackets, c.KernelDropped = b, n, k
}

// stackIDs is every stack a capture's taps are on.
func (c *pktCapture) stackIDs() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := map[int64]bool{}
	var out []int64
	for _, t := range c.Taps {
		if t.StackID != 0 && !seen[t.StackID] {
			seen[t.StackID] = true
			out = append(out, t.StackID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// finishTaps merges the decoded taps and marks the capture ready. A capture whose taps
// all failed is an error, with the first tap's reason.
func (c *pktCapture) finishTaps(hosts map[string]pktHost) {
	c.mu.Lock()
	var ready []*pktTap
	firstErr := ""
	for _, t := range c.Taps {
		if t.State == "ready" && t.decoded != nil {
			ready = append(ready, t)
		} else if firstErr == "" && t.Error != "" {
			firstErr = t.Label + ": " + t.Error
		}
	}
	c.mu.Unlock()
	if len(ready) == 0 {
		if firstErr == "" {
			firstErr = "no tap produced a capture"
		}
		c.fail(fmt.Errorf("%s", firstErr))
		return
	}
	d := pktMerge(ready, hosts)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.decoded, c.Live = d, false
	if len(ready) == 1 {
		c.raw = ready[0].raw
	}
	c.Summary = pktSummarize(d)
	c.Hosts = pktHostsSeen(d, hosts, c.Taps)
	if c.Engine == "" {
		c.Engine = d.Engine
	}
	c.State = "ready"
	c.End = time.Now().UTC().Format(time.RFC3339)
	go pktSave(c)
}

// pktTapLabelPrefix shortens labels for a tap id when nothing better exists.
func pktTapIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("t%d", i+1)
	}
	return out
}

// pktTapByID finds a tap of a capture.
func (c *pktCapture) tapByID(id string) *pktTap {
	for _, t := range c.Taps {
		if t.ID == id || (id == "" && t == c.Taps[0]) {
			return t
		}
	}
	return nil
}

// pktLowerTrim is strings.ToLower(strings.TrimSpace(s)).
func pktLowerTrim(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// pktUploadTaps reads several uploaded capture files as one capture, a tap each. A file
// may say which host it was taken on (form field host_<n>, the n-th file from 1, an IP
// address); otherwise the address that is an endpoint of most of its frames is taken.
func (a *App) pktUploadTaps(w http.ResponseWriter, r *http.Request, files []*multipart.FileHeader) {
	if len(files) > pktMaxTaps {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("at most %d files can be read as one capture", pktMaxTaps))
		return
	}
	engine := pktLowerTrim(r.FormValue("engine"))
	switch engine {
	case pktEngineMySQL, pktEnginePostgres, pktEngineMongoDB, pktEngineValkey:
	default:
		engine = ""
	}
	c := &pktCapture{ID: qrNewID(), Source: "upload", Engine: engine, State: "decoding",
		Start: time.Now().UTC().Format(time.RFC3339), mu: &sync.Mutex{}}
	var labels []string
	total := 0
	for i, fh := range files {
		f, err := fh.Open()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "could not read "+fh.Filename)
			return
		}
		buf, err := io.ReadAll(io.LimitReader(f, pktMaxCapBytes+1))
		f.Close()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "could not read "+fh.Filename)
			return
		}
		total += len(buf)
		if total > pktMaxCapBytes {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the files are over the %s limit together", pktBytes(pktMaxCapBytes)))
			return
		}
		// Every protocol the decoder knows, on its well-known port: a file taken on a
		// client or a directory holds several, and none of them is "the" server port.
		d, err := pktDecode(buf, pktDecodeOpts{PortRoles: pktKnownPortRoles(), Engine: engine, NoDefault: true,
			MaxPackets: pktMaxPackets / len(files)})
		if err != nil {
			writeErr(w, http.StatusBadRequest, fh.Filename+": "+err.Error())
			return
		}
		t := &pktTap{ID: fmt.Sprintf("t%d", i+1), Label: fh.Filename, Source: "upload", State: "ready",
			raw: buf, decoded: d, Command: "(uploaded " + fh.Filename + ")"}
		if host := strings.TrimSpace(r.FormValue(fmt.Sprintf("host_%d", i+1))); host != "" {
			t.Addresses = []string{host}
		}
		c.Taps = append(c.Taps, t)
		labels = append(labels, fh.Filename)
	}
	c.Label = strings.Join(labels, " · ")
	c.Command = fmt.Sprintf("(uploaded %d files, read as one capture)", len(files))
	pktRemember(c)
	c.finishTaps(nil)
	if c.State == "error" {
		writeErr(w, http.StatusBadRequest, c.Error)
		return
	}
	writeJSON(w, http.StatusCreated, c.public())
}
