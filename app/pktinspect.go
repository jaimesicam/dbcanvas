package main

// pktinspect.go — the Packet Inspector's HTTP surface and capture registry.
//
// A capture is: pick a running MySQL node, run tcpdump on it for a few seconds
// (pktcap.go), pull the pcap back, decode it (pktdecode.go / pktmysql.go), and keep
// the result in memory for the browser to page through.
//
// Captures live in memory rather than in SQLite, like Query Runner's and
// Benchmark's runs: a decoded capture is large, worthless once the stack is gone,
// and nothing here needs to survive a restart. The raw bytes are kept alongside the
// decode so the detail panel can show a real hex dump and the file can be
// downloaded into Wireshark.
//
// Every list endpoint is range-addressable — by packet number, by time, by stream,
// by protocol, and by "only rows with issues". The browser holds no more than a
// window of a capture that may be hundreds of thousands of packets, and the
// timeline asks for bucket counts over exactly the range it is drawing.

import (
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------- registry

// pktCapture is one capture and its decode.
type pktCapture struct {
	ID       string `json:"id"`
	StackID  int64  `json:"stackId"`
	Stack    string `json:"stackName"`
	NodeID   string `json:"nodeId"`
	Label    string `json:"label"`
	Engine   string `json:"engine"`
	Port     int    `json:"port"`
	Iface    string `json:"iface"`
	Command  string `json:"command"` // the tcpdump line that ran, shown in the UI
	Filter   string `json:"filter"`
	Source   string `json:"source"`   // node | upload
	NodeType string `json:"nodeType"` // pxc, mysql, mariadbgalera, an AiO kind…
	// Ports maps every captured port to the protocol it carries, so the UI can say
	// what a Galera/GCS row is and the decoder knows not to read it as MySQL.
	Ports map[int]string `json:"ports,omitempty"`

	State  string `json:"state"` // capturing | decoding | ready | error | stopped
	Error  string `json:"error,omitempty"`
	Start  string `json:"start"`
	End    string `json:"end,omitempty"`
	Wanted int    `json:"wantedSeconds"`

	// Live progress while tcpdump runs.
	Bytes         int64 `json:"bytes"`
	NodePackets   int   `json:"nodePackets"`
	KernelDropped int   `json:"kernelDropped"`
	// SizeCapped is set when the capture was stopped early because the file reached
	// the byte ceiling — the decode is still valid, it just does not cover the whole
	// requested duration.
	SizeCapped bool `json:"sizeCapped"`

	// A server error log uploaded alongside the pcap. The records a capture cannot
	// contain (aborted connections, DNS, TLS, listener) live in the server's own log,
	// and an uploaded capture has no node to read one from — so it can be carried with
	// the pcap instead. See pktserverlog.go.
	LogFile  string `json:"logFile,omitempty"`
	LogCount int    `json:"logCount,omitempty"`

	// Decode results.
	Summary pktSummary `json:"summary"`

	// Taps are where the capture recorded (pkttaps.go): one for a capture of one node,
	// several for a path. The fields above describe the first tap, as they always have.
	// Hosts names every address the capture holds.
	Taps  []*pktTap `json:"taps,omitempty"`
	Hosts []pktHost `json:"hosts,omitempty"`
	// Stored is set once the capture is kept on disk (pktstore.go) and survives a restart.
	Stored bool `json:"stored"`
	// Recorder is set for a flight recording: its ring, triggers and what fired.
	Recorder *pktRecorderInfo `json:"recorder,omitempty"`
	// Live is set while a running capture's frames so far can be read (pktlive.go).
	Live bool `json:"live,omitempty"`

	// What the capture was for (pktaction.go, pktrecipe.go, pkttryit.go): the action run
	// once every tap listened, the recipe it came from, and the capture it repeats with a
	// delay added (Try it).
	Action       *pktActionResult `json:"action,omitempty"`
	Recipe       string           `json:"recipe,omitempty"`
	ComparedWith string           `json:"comparedWith,omitempty"`
	TryIt        *pktTryItInfo    `json:"tryIt,omitempty"`
	// Request is the request that started the capture, without the action's password or
	// confirmation, so Capture again can repeat its recipe, path filters and action.
	Request *pktStartBody `json:"request,omitempty"`

	raw        []byte
	logEntries []pktLogEntry
	decoded    *pktDecoded
	cancel     context.CancelFunc
	// A POINTER mutex, so public() can hand back a copy of this struct without
	// copying a lock (go vet rejects that, rightly: two copies of a mutex protect
	// nothing). Everything unexported here is skipped by encoding/json.
	mu *sync.Mutex

	// start is the request that started the capture, for Try it to repeat; action is its
	// action with the password, which pktRunAction clears once the action has run.
	start     pktStartBody
	action    *pktActionSpec
	actionRun *pktActionRun

	// A flight recording (pktrecorder.go): its ring and triggers, and the frames already
	// checked against them.
	ring        *pktRing
	triggers    []pktTrigger
	ringChecked map[string]bool
	recRun      *pktRecRun // segments, followed logs, watched runs (pktrectrig.go)
}

// pktSummary is the headline the UI shows above the timeline.
type pktSummary struct {
	Packets   int            `json:"packets"`
	Streams   int            `json:"streams"`
	Bytes     int            `json:"bytes"`
	FirstTS   float64        `json:"firstTs"`
	LastTS    float64        `json:"lastTs"`
	Protos    map[string]int `json:"protos"`
	IssueTop  []pktIssueStat `json:"issueTop"`
	Queries   int            `json:"queries"`
	Errors    int            `json:"errors"`
	TLSStream int            `json:"tlsStreams"`
	Dropped   int            `json:"dropped"`
	Truncated int            `json:"truncated"`
	Format    string         `json:"format"`
	LinkType  int            `json:"linkType"`
}

// pktIssueStat is one issue kind and how often it appeared, so the summary can say
// "17 retransmissions" without the browser walking every packet.
type pktIssueStat struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

var pktCaptures = struct {
	sync.Mutex
	m     map[string]*pktCapture
	order []string
}{m: map[string]*pktCapture{}}

// pktKeep is how many captures are retained per app process. Each one holds its raw
// bytes, so this is a memory budget as much as a history length.
const pktKeep = 12

func pktRemember(c *pktCapture) {
	pktStoreLoad()
	pktCaptures.Lock()
	defer pktCaptures.Unlock()
	pktCaptures.m[c.ID] = c
	pktCaptures.order = append(pktCaptures.order, c.ID)
	// Only the newest pktKeep stay decoded in memory. Older ones kept on disk keep their
	// record and are decoded again when opened (pktstore.go); one that is not kept goes.
	inMemory := 0
	for i := len(pktCaptures.order) - 1; i >= 0; i-- {
		id := pktCaptures.order[i]
		old := pktCaptures.m[id]
		if old == nil {
			continue
		}
		old.mu.Lock()
		decoded := old.decoded != nil || old.State == "capturing" || old.State == "decoding"
		stored := old.Stored
		old.mu.Unlock()
		if !decoded {
			continue
		}
		if inMemory++; inMemory <= pktKeep {
			continue
		}
		if stored {
			old.mu.Lock()
			old.raw, old.decoded = nil, nil
			for _, t := range old.Taps {
				t.raw, t.decoded = nil, nil
			}
			old.mu.Unlock()
			continue
		}
		delete(pktCaptures.m, id)
		pktCaptures.order = append(pktCaptures.order[:i], pktCaptures.order[i+1:]...)
	}
	for len(pktCaptures.order) > pktStoreKeep+pktKeep {
		delete(pktCaptures.m, pktCaptures.order[0])
		pktCaptures.order = pktCaptures.order[1:]
	}
}

func pktGet(id string) *pktCapture {
	pktStoreLoad()
	pktCaptures.Lock()
	defer pktCaptures.Unlock()
	return pktCaptures.m[id]
}

// pktList returns the caller's captures, newest first.
func pktList() []*pktCapture {
	pktStoreLoad()
	pktCaptures.Lock()
	defer pktCaptures.Unlock()
	out := []*pktCapture{}
	for i := len(pktCaptures.order) - 1; i >= 0; i-- {
		c := pktCaptures.m[pktCaptures.order[i]]
		if c == nil {
			continue
		}
		out = append(out, c)
	}
	return out
}

// ---------------------------------------------------------------- targets

// handlePktTargets lists the nodes a capture can be taken on: the MySQL family and
// the PostgreSQL family, which are the two protocols the decoder speaks. A MongoDB
// node is deliberately absent — a capture of one would decode as "TCP data", which
// is worse than not offering it.
//
// The same list logic serves the Query Runner, so an All-in-One instance shows up
// with its own slot port rather than 3306 or 5432.
func (a *App) handlePktTargets(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, a.listPktTargets())
}

// listPktTargets is every node a capture can be taken on: the SQL families from
// listSQLTargets, plus every running MongoDB process.
//
// It cannot just reuse listBenchTargets, which also covers MongoDB, because that list
// deliberately offers **only the mongos** of a sharded cluster — the benchmark writes
// data, and a shard member or a config server would reject it. For a capture the opposite
// is true: a shard member is where routed commands arrive with their shard versions, and a
// config server is where the routing table is read. Those are two of the most interesting
// vantage points in a sharded cluster, so all of them are offered.
func (a *App) listPktTargets() []qrTarget {
	out := []qrTarget{}
	for _, t := range a.listSQLTargets() {
		switch t.Engine {
		case pktEngineMySQL, pktEnginePostgres:
			out = append(out, t)
		}
	}
	// Valkey nodes come from the same walk as MongoDB's below, because neither is in
	// listSQLTargets — see listPktValkeyTargets.
	out = append(out, a.listPktValkeyTargets()...)
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		for _, n := range doc.Nodes {
			// An All-in-One node's MongoDB instances are separate targets; its SQL ones
			// came from listSQLTargets above.
			if n.Type == "aio" {
				dep, err := a.store.GetDeployment(st.ID, n.ID)
				if err != nil || dep.State != DeployRunning {
					continue
				}
				for _, m := range aioTargetableInstances(dep) {
					if aioEngineForKind(m.Kind) != pktEngineMongoDB {
						continue
					}
					out = append(out, qrTarget{
						StackID: st.ID, StackName: st.Name,
						NodeID: aioJoinTarget(n.ID, m.Inst),
						Label:  aioTargetLabel(n.Label, m),
						Engine: pktEngineMongoDB, Type: m.Kind, Port: m.Ports.Client,
						Host: fqdnOf(m.Inst, envOr("DOMAIN", "example.net")),
					})
				}
				continue
			}
			if engineForType(n.Type) != pktEngineMongoDB {
				continue
			}
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err != nil || dep.State != DeployRunning {
				continue
			}
			label := n.Label
			// A sharded cluster's members are only distinguishable by role, and which one
			// a capture is taken on decides what it will contain.
			if n.Role != "" && n.Role != "regular" {
				label += " (" + n.Role + ")"
			}
			out = append(out, qrTarget{
				StackID: st.ID, StackName: st.Name, NodeID: n.ID, Label: label,
				Engine: pktEngineMongoDB, Type: n.Type, Port: mongoClientPort,
				Host: fqdnOf(stackHostnames(doc)[n.ID], envOr("DOMAIN", "example.net")),
			})
		}
	}
	return out
}

// pktResolveTarget resolves a capture target to its engine, container, label and port.
//
// It delegates to resolveNodeCredsPort — the resolver the Query Runner and Benchmark
// share — and handles Valkey itself, because engineForType maps only the SQL and MongoDB
// families: those two features need credentials and a query language, and Valkey is
// neither's target. A capture needs none of that. It needs a container to run tcpdump in
// and a port to filter on, which is why this wrapper exists rather than a change to a
// function three features depend on.
func (a *App) pktResolveTarget(stackID int64, target string) (engine, containerID, label, dbUser, dbPass string, port int, err error) {
	engine, containerID, label, dbUser, dbPass, port, err = a.resolveNodeCredsPort(stackID, target)
	if err == nil {
		return engine, containerID, label, dbUser, dbPass, port, nil
	}
	// Not a SQL/Mongo target. Valkey?
	st, e := a.store.GetStack(stackID)
	if e != nil {
		return "", "", "", "", "", 0, err
	}
	nodeID, inst := aioSplitTarget(target)
	dep, e2 := a.store.GetDeployment(stackID, nodeID)
	if e2 != nil || dep.State != DeployRunning || dep.ContainerID == "" {
		return "", "", "", "", "", 0, fmt.Errorf("node is not running")
	}
	if inst != "" {
		m, ok := aioFindInstance(dep, inst)
		if !ok || aioFamilyOf(m.Kind) != famValkey {
			return "", "", "", "", "", 0, err
		}
		return pktEngineValkey, dep.ContainerID, aioTargetLabel(nodeID, m), "", "", m.Ports.Client, nil
	}
	for _, n := range buildDoc(st).Nodes {
		if n.ID != nodeID {
			continue
		}
		if n.Type != "valkey" && n.Type != "valkeycluster" {
			return "", "", "", "", "", 0, err
		}
		return pktEngineValkey, dep.ContainerID, n.Label, "", "", valkeyClientPort, nil
	}
	return "", "", "", "", "", 0, err
}

// listPktValkeyTargets is every running Valkey node, standalone or clustered.
//
// Valkey is in none of the shared target lists: the Query Runner is SQL-only and the
// benchmark drives SQL and MongoDB, so this is the Packet Inspector's own walk. Every
// member of a cluster is offered, not just one — which member a capture is taken on
// decides whether it holds the slots being asked for, and therefore whether it holds the
// MOVED replies that are the most interesting thing on a cluster's client port.
func (a *App) listPktValkeyTargets() []qrTarget {
	out := []qrTarget{}
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		for _, n := range doc.Nodes {
			if n.Type == "aio" {
				dep, err := a.store.GetDeployment(st.ID, n.ID)
				if err != nil || dep.State != DeployRunning {
					continue
				}
				for _, m := range aioTargetableInstances(dep) {
					// aioEngineForKind answers "" for Valkey — it maps the SQL and Mongo
					// families only, because those are the query-target engines. The
					// family is what identifies a Valkey instance.
					if aioFamilyOf(m.Kind) != famValkey {
						continue
					}
					out = append(out, qrTarget{
						StackID: st.ID, StackName: st.Name,
						NodeID: aioJoinTarget(n.ID, m.Inst),
						Label:  aioTargetLabel(n.Label, m),
						Engine: pktEngineValkey, Type: m.Kind, Port: m.Ports.Client,
						Host: fqdnOf(m.Inst, envOr("DOMAIN", "example.net")),
					})
				}
				continue
			}
			if n.Type != "valkey" && n.Type != "valkeycluster" {
				continue
			}
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err != nil || dep.State != DeployRunning {
				continue
			}
			out = append(out, qrTarget{
				StackID: st.ID, StackName: st.Name, NodeID: n.ID, Label: n.Label,
				Engine: pktEngineValkey, Type: n.Type, Port: valkeyClientPort,
				Host: fqdnOf(stackHostnames(doc)[n.ID], envOr("DOMAIN", "example.net")),
			})
		}
	}
	return out
}

// pktTargetRoles is every port a capture of this target should cover, mapped to the
// protocol it carries.
//
// A clustered node is the case that makes this necessary, and the two engines put
// their cluster traffic in different places. A PXC member's is on Galera's 4567
// (group communication), 4568 (IST) and 4444 (SST), none of which is the MySQL
// protocol, and a capture of 3306 alone shows none of the replication that makes PXC
// interesting. A Patroni member's is on 8008 (Patroni's own REST API) and 2379/2380
// (etcd, where the leader lock lives) — while its PostgreSQL replication is on 5432
// with everything else, because a walsender connection is just a connection.
//
// An All-in-One instance uses its slot's ports instead of the defaults — several
// instances share one container, so 4567 or 8008 can only belong to one of them (see
// aioPortsFor).
func (a *App) pktTargetRoles(stackID int64, target string, port int, engine string) (map[int]string, string) {
	baseRole := pktRoleMySQL
	switch engine {
	case pktEnginePostgres:
		baseRole = pktRolePostgres
	case pktEngineMongoDB:
		baseRole = pktRoleMongo
	case pktEngineValkey:
		baseRole = pktRoleValkey
	}
	roles := map[int]string{port: baseRole}
	nodeID, inst := aioSplitTarget(target)
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return roles, ""
	}
	if inst != "" {
		dep, err := a.store.GetDeployment(stackID, nodeID)
		if err != nil {
			return roles, ""
		}
		m, ok := aioFindInstance(dep, inst)
		if !ok {
			return roles, ""
		}
		switch {
		case aioMySQLShape(m.Kind) == shapeGalera:
			// The instance's own slot: group/IST/SST are fixed offsets inside it.
			roles[m.Ports.Group] = pktRoleGaleraGCS
			roles[m.Ports.IST] = pktRoleGaleraIST
			roles[m.Ports.SST] = pktRoleGaleraSST
		case m.Kind == "patroni":
			// Likewise for a Patroni instance: REST and both etcd ports come from
			// the slot, never from the well-known numbers.
			roles[m.Ports.REST] = pktRolePatroniREST
			roles[m.Ports.EtcdCli] = pktRoleEtcdClient
			roles[m.Ports.EtcdPr] = pktRoleEtcdPeer
		}
		return roles, m.Kind
	}
	doc := buildDoc(st)
	for _, n := range doc.Nodes {
		if n.ID != nodeID {
			continue
		}
		switch n.Type {
		case "pxc", "mariadbgalera":
			// PXC and MariaDB Galera both speak wsrep on the standard ports.
			return pktGaleraPortRoles(port), n.Type
		case "patroni":
			return pktPGPortRoles(port), n.Type
		case "pg", "repmgr", "pgstream", "spock":
			// No sidecar protocols: repmgr's daemon and Spock's apply workers are
			// PostgreSQL connections like any other, and both are on 5432.
			return roles, n.Type
		case "valkeycluster":
			if frameByID(doc, n.FrameID).ValkeyMode == "sentinel" {
				return pktSentinelPortRoles(port), n.Type
			}
			// A clustered Valkey node has a second protocol on the client port + 10000:
			// the binary gossip bus, where failure detection and failover votes happen.
			return pktValkeyPortRoles(port), n.Type
		case "valkey":
			// A standalone has only RESP — replication rides the client port.
			return roles, n.Type
		case "psm", "psmrs", "psmdb":
			// MongoDB has nothing to add either, for the opposite reason: mongod,
			// mongos and the config servers all listen on 27017, and heartbeats,
			// elections, oplog tailing and routed commands share it with the
			// application. They are told apart by content (pktmongorepl.go).
			return roles, n.Type
		}
		return roles, n.Type
	}
	return roles, ""
}

// ---------------------------------------------------------------- start / stop

// pktStartBody is the capture request from the browser.
type pktStartBody struct {
	StackID  int64  `json:"stackId"`
	NodeID   string `json:"nodeId"`
	Seconds  int    `json:"seconds"`
	Packets  int    `json:"packets"`
	Snaplen  int    `json:"snaplen"`
	Filter   string `json:"filter"`
	Iface    string `json:"iface"`
	AllPorts bool   `json:"allPorts"`
	Toward   string `json:"toward,omitempty"` // a pod's address: see pktTapSpec
	// Taps asks for a capture on several nodes at once (pkttaps.go). Empty is the capture
	// of one node above. Duration, packets and snaplen apply to every tap.
	Taps []pktTapSpec `json:"taps"`
	// SkipFailed starts the capture without the taps that could not start, instead of
	// refusing it.
	SkipFailed bool `json:"skipFailed"`
	// Action runs once every tap is listening (pktaction.go); Recipe names the recipe the
	// capture follows (pktrecipe.go). Ring and Triggers are the flight recorder's
	// (pkttrigger.go, pktrecorder.go).
	Action   *pktActionSpec `json:"action,omitempty"`
	Recipe   string         `json:"recipe,omitempty"`
	Ring     *pktRing       `json:"ring,omitempty"`
	Triggers []pktTrigger   `json:"triggers,omitempty"`
}

func (a *App) handlePktStart(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var body pktStartBody
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	c, code, err := a.pktStart(r.Context(), body)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, code, c.public())
}

// pktStart starts a capture and returns once every tap listens, with the status to answer. The
// Database Explorer starts one the same way before it runs a statement (dexoutcapture.go).
func (a *App) pktStart(rctx context.Context, body pktStartBody) (*pktCapture, int, error) {
	specs := body.Taps
	single := len(specs) == 0
	if single {
		specs = []pktTapSpec{{StackID: body.StackID, NodeID: body.NodeID, Iface: body.Iface, Filter: body.Filter, AllPorts: body.AllPorts, Toward: body.Toward}}
	}
	if len(specs) > pktMaxTaps {
		return nil, http.StatusBadRequest, fmt.Errorf("a capture has at most %d taps", pktMaxTaps)
	}
	seconds := pktClamp(body.Seconds, 1, pktMaxSeconds, 20)
	// The packet ceiling is per capture: shared between the taps, so a path of four
	// nodes decodes no more than one node may.
	packets := pktClamp(body.Packets, 100, pktMaxCapPackets, 50000)
	if n := len(specs); n > 1 {
		packets = pktClamp(pktMaxPackets/n, 100, pktMaxCapPackets, packets)
		if p := pktClamp(body.Packets, 100, pktMaxCapPackets, 50000); p < packets {
			packets = p
		}
	}
	snaplen := pktClamp(body.Snaplen, 64, 262144, 65535)

	id := qrNewID()
	c := &pktCapture{ID: id, Source: "node", State: "capturing", Wanted: seconds,
		Start: time.Now().UTC().Format(time.RFC3339), mu: &sync.Mutex{}}
	seen := map[string]bool{}
	for i, sp := range specs {
		key := fmt.Sprintf("%d/%s", sp.StackID, sp.NodeID)
		if seen[key] {
			return nil, http.StatusBadRequest, fmt.Errorf("the same node is tapped twice: %s", sp.NodeID)
		}
		seen[key] = true
		if err := pktValidateFilter(sp.Filter); err != nil {
			return nil, http.StatusBadRequest, err
		}
		if err := pktValidatePathFilter(sp.PathFilter); err != nil {
			return nil, http.StatusBadRequest, err
		}
		t, err := a.pktTapTarget(sp.StackID, sp.NodeID, !single)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		t.ID, t.Role, t.toward = fmt.Sprintf("t%d", i+1), sp.Role, strings.TrimSpace(sp.Toward)
		// "All ports" keeps the user's own filter but drops the port term, for chasing
		// something that is not on the database port at all (a health check, DNS). A
		// path's filter replaces the port term the same way (pktTapFilter).
		filter, noFilter := pktTapFilter(sp)
		t.req = pktCapRequest{
			Engine: t.Engine, Seconds: seconds, Packets: packets, Snaplen: snaplen,
			Port: t.Port, Roles: t.Ports, Filter: filter, Iface: strings.TrimSpace(sp.Iface),
			NoFilter: noFilter,
		}
		t.Filter = pktBPF(t.req)
		c.Taps = append(c.Taps, t)
	}
	if err := a.pktPrepareAction(&body, c); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if body.Ring != nil {
		// A recorder waits for its trigger: its duration is how long it may wait, and
		// it is bounded by the ring, not by a packet count.
		ring := *body.Ring
		c.ring, c.triggers = &ring, body.Triggers
		c.Recorder = &pktRecorderInfo{Ring: ring, Triggers: body.Triggers, State: "armed"}
		for _, t := range c.Taps {
			t.req.RingSlice = pktRingSlice
		}
		if err := a.pktRecorderStart(rctx, c); err != nil {
			return nil, http.StatusBadRequest, err
		}
	}
	first := c.Taps[0]
	c.StackID, c.Stack, c.NodeID, c.Label, c.Engine, c.Port = first.StackID, first.Stack, first.NodeID, first.Label, first.Engine, first.Port
	c.NodeType, c.Ports, c.Filter = first.NodeType, first.Ports, first.Filter
	if len(c.Taps) > 1 {
		labels := make([]string, len(c.Taps))
		for i, t := range c.Taps {
			labels[i] = t.Label
		}
		c.Label = strings.Join(labels, " · ")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds+120)*time.Second)
	c.cancel = cancel
	a.pktStartTaps(ctx, c)
	var failed []string
	started := 0
	for _, t := range c.Taps {
		if t.State == "capturing" {
			started++
		} else {
			failed = append(failed, t.Label+": "+t.Error)
		}
	}
	if len(failed) > 0 && (started == 0 || !body.SkipFailed) {
		for _, t := range c.Taps {
			if t.State == "capturing" {
				a.pktStopCapture(context.Background(), t.containerID, c.ID+"-"+t.ID)
				a.pktFetchCapture(context.Background(), t.containerID, c.ID+"-"+t.ID) // removes the file
			}
		}
		a.pktDropHelpers(context.Background(), c)
		cancel()
		if single {
			return nil, http.StatusBadGateway, fmt.Errorf("%s", first.Error)
		}
		return nil, http.StatusBadGateway, fmt.Errorf("could not start every tap: %s — start again with skipFailed to capture without them", strings.Join(failed, "; "))
	}
	for _, t := range c.Taps {
		if t.State != "capturing" {
			t.State = "skipped"
		}
	}
	c.Command, c.Iface = first.Command, first.Iface
	pktRemember(c)

	// The capture runs on the nodes; this goroutine watches it, then reads each file
	// back, decodes it and merges the taps. The browser polls the capture until it is
	// ready.
	a.pktRecorderArm(ctx, c)
	go a.pktRunTaps(ctx, cancel, c)

	return c, http.StatusAccepted, nil
}

// pktRunCapture polls the node until tcpdump finishes, then fetches and decodes.
func (a *App) pktRunCapture(ctx context.Context, cancel context.CancelFunc, c *pktCapture, containerID string, req pktCapRequest) {
	defer cancel()
	deadline := time.Now().Add(time.Duration(req.Seconds)*time.Second + 30*time.Second)
	for {
		select {
		case <-ctx.Done():
			// A stop request cancels the context; the capture is still on the node
			// and worth decoding, so fall through to the fetch below.
		case <-time.After(time.Second):
		}
		stat, err := a.pktPollCapture(context.WithoutCancel(ctx), containerID, c.ID)
		if err == nil {
			c.mu.Lock()
			c.Bytes, c.NodePackets, c.KernelDropped = stat.Bytes, stat.Packets, stat.KernelDropped
			c.mu.Unlock()
		}
		// A capture may now run for an hour, which on a busy node can reach a file
		// size that cannot be read back at all. Stop at the byte ceiling and keep
		// what was captured, rather than letting it run to something unusable.
		if err == nil && stat.Bytes >= pktMaxCapBytes {
			a.pktStopCapture(context.WithoutCancel(ctx), containerID, c.ID)
			c.mu.Lock()
			c.SizeCapped = true
			c.mu.Unlock()
			break
		}
		if (err == nil && !stat.Running) || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
	}

	// Read and decode on a context of their own: the capture's own deadline may
	// have just expired, and the file still has to come back.
	fetchCtx, fcancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer fcancel()

	c.mu.Lock()
	if c.State == "capturing" {
		c.State = "decoding"
	}
	c.mu.Unlock()

	// tcpdump may still be flushing its last buffer.
	a.pktStopCapture(fetchCtx, containerID, c.ID)
	buf, err := a.pktFetchCapture(fetchCtx, containerID, c.ID)
	if err != nil {
		c.fail(err)
		return
	}
	c.finish(buf, req.Port, req.Roles, req.Engine)
}

// fail records a capture-level failure.
func (c *pktCapture) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.State, c.Error = "error", err.Error()
	c.End = time.Now().UTC().Format(time.RFC3339)
}

// finish decodes the capture bytes and marks it ready.
func (c *pktCapture) finish(buf []byte, serverPort int, roles map[int]string, engine string) {
	d, err := pktDecode(buf, pktDecodeOpts{ServerPort: serverPort, PortRoles: roles, Engine: engine})
	if err != nil {
		c.fail(err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.raw, c.decoded = buf, d
	c.Summary = pktSummarize(d)
	// An upload may not have said which protocol it holds; the decoder worked it out
	// from the bytes, and that answer is what the UI should show.
	c.Engine = d.Engine
	c.State = "ready"
	c.End = time.Now().UTC().Format(time.RFC3339)
	go pktSave(c)
}

// public is a copy safe to serialise (no mutex, no payload bytes).
func (c *pktCapture) public() pktCapture {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *c
	cp.raw, cp.decoded, cp.cancel = nil, nil, nil
	if c.Recorder != nil {
		rec := *c.Recorder // the recorder goes on changing while the copy is written out
		cp.Recorder = &rec
	}
	if len(c.Taps) > 0 {
		cp.Taps = make([]*pktTap, len(c.Taps))
		for i, t := range c.Taps {
			tc := *t
			tc.raw, tc.decoded = nil, nil
			cp.Taps[i] = &tc
		}
	}
	return cp
}

// pktSummarize builds the headline stats for a decoded capture.
func pktSummarize(d *pktDecoded) pktSummary {
	s := pktSummary{
		Packets: len(d.Packets), Streams: len(d.Streams), Protos: map[string]int{},
		Dropped: d.Dropped, Truncated: d.Truncat, Format: d.Format, LinkType: d.LinkType,
	}
	counts := map[string]int{}
	for i, p := range d.Packets {
		s.Bytes += p.FrameLen
		s.Protos[p.Proto]++
		if i == 0 {
			s.FirstTS = p.TSUnix
		}
		s.LastTS = p.TSUnix
		for _, is := range p.Issues {
			counts[pktIssueKind(is)]++
		}
	}
	for _, st := range d.Streams {
		s.Queries += st.Queries
		s.Errors += st.Errors
		if st.TLS {
			s.TLSStream++
		}
	}
	for k, n := range counts {
		s.IssueTop = append(s.IssueTop, pktIssueStat{Kind: k, Count: n})
	}
	sort.Slice(s.IssueTop, func(i, j int) bool {
		if s.IssueTop[i].Count != s.IssueTop[j].Count {
			return s.IssueTop[i].Count > s.IssueTop[j].Count
		}
		return s.IssueTop[i].Kind < s.IssueTop[j].Kind
	})
	return s
}

// pktIssueKind reduces an issue message to its kind, so "TCP gap — 1448 bytes
// missing" and "TCP gap — 2896 bytes missing" count as one thing in the summary and
// as one entry in the UI's filter.
func pktIssueKind(s string) string {
	if i := strings.Index(s, " — "); i > 0 {
		return s[:i]
	}
	if i := strings.Index(s, ":"); i > 0 {
		return s[:i]
	}
	if i := strings.Index(s, " ("); i > 0 {
		return s[:i]
	}
	return s
}

func (a *App) handlePktStop(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	c.mu.Lock()
	if c.State == "capturing" {
		c.State = "decoding"
	}
	cancel := c.cancel
	c.mu.Unlock()
	if cancel != nil {
		cancel() // pktRunCapture notices, stops tcpdump, and decodes what there is
	}
	writeJSON(w, http.StatusOK, c.public())
}

// ---------------------------------------------------------------- list / detail

func (a *App) handlePktList(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	out := []pktCapture{}
	for _, c := range pktList() {
		out = append(out, c.public())
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handlePktGet(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	pub := c.public()
	a.pktCoreIDFill(&pub) // the core taken at the hit, by its Core dump id (pktcore.go)
	writeJSON(w, http.StatusOK, pub)
}

// pktOwned resolves the capture in the URL and checks the caller may see it.
func (a *App) pktOwned(w http.ResponseWriter, r *http.Request) (*pktCapture, bool) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	c := pktGet(r.PathValue("id"))
	if c == nil {
		writeErr(w, http.StatusNotFound, "capture not found (it was deleted, or removed to make room for newer ones)")
		return nil, false
	}
	return c, true
}

// pktQuery is the range/filter a list or timeline request asks for. Every field is
// optional; together they are what makes the timeline configurable rather than a
// fixed window.
type pktQuery struct {
	FromNo  int     // packet number, inclusive (1-based)
	ToNo    int     // packet number, inclusive
	FromTS  float64 // epoch seconds
	ToTS    float64
	Stream  int    // -1 = all
	Proto   string // "" = all
	Issue   string // issue kind, or "any"
	Dir     string // c2s | s2c
	Search  string // substring of Info/Query, case-insensitive
	Limit   int
	Offset  int
	Buckets int
	// Around asks for the page containing the packet nearest this timestamp, instead
	// of a page at a fixed offset. It is what lets a click on a server-log record jump
	// the packet list to that moment WITHOUT disturbing the range or the filters the
	// user set — only the paging moves.
	Around float64
}

func pktParseQuery(r *http.Request) pktQuery {
	q := r.URL.Query()
	out := pktQuery{
		FromNo: atoiDef(q.Get("fromNo"), 0), ToNo: atoiDef(q.Get("toNo"), 0),
		Stream: atoiDef(q.Get("stream"), -1),
		Proto:  strings.TrimSpace(q.Get("proto")),
		Issue:  strings.TrimSpace(q.Get("issue")),
		Dir:    strings.TrimSpace(q.Get("dir")),
		Search: strings.ToLower(strings.TrimSpace(q.Get("q"))),
		Limit:  pktClamp(atoiDef(q.Get("limit"), 0), 1, 5000, 500),
		Offset: atoiDef(q.Get("offset"), 0),
	}
	// As few as two buckets is a legitimate ask when zoomed into a handful of
	// packets; the ceiling is what a strip a few hundred pixels wide can show.
	out.Buckets = pktClamp(atoiDef(q.Get("buckets"), 0), 2, 2000, 200)
	out.FromTS, _ = strconv.ParseFloat(q.Get("fromTs"), 64)
	out.ToTS, _ = strconv.ParseFloat(q.Get("toTs"), 64)
	out.Around, _ = strconv.ParseFloat(q.Get("around"), 64)
	return out
}

// match reports whether a packet belongs in the requested range.
func (q pktQuery) match(p *pktPacket) bool {
	if q.FromNo > 0 && p.No < q.FromNo {
		return false
	}
	if q.ToNo > 0 && p.No > q.ToNo {
		return false
	}
	if q.FromTS > 0 && p.TSUnix < q.FromTS {
		return false
	}
	if q.ToTS > 0 && p.TSUnix > q.ToTS {
		return false
	}
	if q.Stream >= 0 && p.Stream != q.Stream {
		return false
	}
	if q.Proto != "" && !strings.EqualFold(q.Proto, p.Proto) {
		return false
	}
	if q.Dir != "" && q.Dir != p.Dir {
		return false
	}
	switch {
	case q.Issue == "any":
		if len(p.Issues) == 0 {
			return false
		}
	case q.Issue != "":
		found := false
		for _, is := range p.Issues {
			if pktIssueKind(is) == q.Issue {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if q.Search != "" &&
		!strings.Contains(strings.ToLower(p.Info), q.Search) &&
		!strings.Contains(strings.ToLower(p.Query), q.Search) &&
		!strings.Contains(strings.ToLower(p.Src), q.Search) &&
		!strings.Contains(strings.ToLower(p.Dst), q.Search) {
		return false
	}
	return true
}

// pktAroundPage finds the packet nearest q.Around among the ones the query admits, and
// the page offset that puts it in the middle of a page.
//
// Only matched packets are candidates: sending the list to a packet the user's own filters
// exclude would misrepresent what the list contains. Extracted from the handler so the
// rule is tested directly rather than re-implemented in a test.
func pktAroundPage(d *pktDecoded, q pktQuery) (offset, nearestNo int, delta float64) {
	idx, best, n := -1, math.MaxFloat64, 0
	for i := range d.Packets {
		p := &d.Packets[i]
		if !q.match(p) {
			continue
		}
		if dist := math.Abs(p.TSUnix - q.Around); dist < best {
			best, idx, nearestNo, delta = dist, n, p.No, p.TSUnix-q.Around
		}
		n++
	}
	if idx < 0 {
		return 0, 0, 0
	}
	// Centre it, so the rows either side of the moment are visible too.
	if offset = idx - q.Limit/2; offset < 0 {
		offset = 0
	}
	return offset, nearestNo, delta
}

// handlePktPackets returns one page of the packet list for a range.
//
// With `around=<epoch seconds>` it returns the page holding the packet nearest that
// instant instead of a page at a fixed offset, and names that packet — the reverse of
// following a packet into the log: a server-log record can send the list to the moment it
// describes without touching the range or the filters.
func (a *App) handlePktPackets(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	d := c.snapshot()
	if d == nil {
		writeErr(w, http.StatusConflict, "capture is not decoded yet")
		return
	}
	q := pktParseQuery(r)

	nearestNo, nearestDelta := 0, 0.0
	if q.Around > 0 {
		q.Offset, nearestNo, nearestDelta = pktAroundPage(d, q)
	}

	matched, skipped := 0, 0
	out := make([]pktPacket, 0, q.Limit)
	for i := range d.Packets {
		p := &d.Packets[i]
		if !q.match(p) {
			continue
		}
		matched++
		if skipped < q.Offset {
			skipped++
			continue
		}
		if len(out) < q.Limit {
			out = append(out, *p)
		}
	}
	res := map[string]any{
		"packets": out, "matched": matched, "offset": q.Offset, "limit": q.Limit,
		"total": len(d.Packets), "streams": d.Streams,
	}
	if q.Around > 0 {
		res["nearestNo"] = nearestNo
		res["nearestDelta"] = nearestDelta
		res["around"] = q.Around
	}
	writeJSON(w, http.StatusOK, res)
}

// handlePktTimeline returns bucket counts over a range: the data behind the
// Traffic Timeline. Buckets are computed server-side over the *whole* capture (or
// the requested window when zoomed), so the browser never has to hold every packet
// to draw the density strip.
func (a *App) handlePktTimeline(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	d := c.snapshot()
	if d == nil {
		writeErr(w, http.StatusConflict, "capture is not decoded yet")
		return
	}
	q := pktParseQuery(r)
	writeJSON(w, http.StatusOK, pktBuildTimeline(d, q))
}

// pktTimeline is the timeline payload: the window it covers, and per-bucket counts
// split by severity so the strip can colour itself.
type pktTimeline struct {
	FromTS  float64          `json:"fromTs"`
	ToTS    float64          `json:"toTs"`
	FromNo  int              `json:"fromNo"`
	ToNo    int              `json:"toNo"`
	Buckets []pktTimeBucket  `json:"buckets"`
	Total   int              `json:"total"`
	Kinds   []pktIssueStat   `json:"kinds"`
	Streams []pktStreamBrief `json:"streams"`
}

type pktTimeBucket struct {
	TS       float64 `json:"ts"` // bucket start
	FirstNo  int     `json:"firstNo"`
	LastNo   int     `json:"lastNo"`
	Count    int     `json:"count"`
	Bytes    int     `json:"bytes"`
	Warnings int     `json:"warnings"`
	Errors   int     `json:"errors"`
	Queries  int     `json:"queries"`
}

type pktStreamBrief struct {
	Index  int    `json:"index"`
	Client string `json:"client"`
	Server string `json:"server"`
	Label  string `json:"label"`
}

// pktSevereIssues are the issue kinds the timeline paints red rather than amber:
// something was lost, refused or reset, as opposed to merely slow or large.
//
// The MySQL half is generated from pktErrCatalog so the two cannot drift — adding a
// code to the catalog is enough to make the timeline colour it correctly.
var pktSevereIssues = func() map[string]bool {
	m := map[string]bool{
		"TCP retransmission":             true,
		"TCP reset":                      true,
		"TCP gap":                        true,
		"TCP zero window":                true,
		"TCP duplicate ACK":              true,
		"Connection refused":             true,
		"Connection attempt unanswered":  true,
		"Server closed the connection":   true,
		"TLS alert":                      true,
		"MySQL packet sequence":          true,
		"Compressed protocol negotiated": true,
		"ICMP destination unreachable":   true,
		"ICMP port unreachable":          true,
	}
	for _, label := range pktErrLabels(true) {
		m[label] = true
	}
	return m
}()

func pktBuildTimeline(d *pktDecoded, q pktQuery) pktTimeline {
	tl := pktTimeline{Buckets: []pktTimeBucket{}, Kinds: []pktIssueStat{}, Streams: []pktStreamBrief{}}
	// Range: what the caller asked for, else the whole capture.
	first, last := 0.0, 0.0
	firstNo, lastNo := 0, 0
	var sel []*pktPacket
	kinds := map[string]int{}
	for i := range d.Packets {
		p := &d.Packets[i]
		if !q.match(p) {
			continue
		}
		if len(sel) == 0 {
			first, firstNo = p.TSUnix, p.No
		}
		last, lastNo = p.TSUnix, p.No
		sel = append(sel, p)
		for _, is := range p.Issues {
			kinds[pktIssueKind(is)]++
		}
	}
	tl.FromTS, tl.ToTS, tl.FromNo, tl.ToNo, tl.Total = first, last, firstNo, lastNo, len(sel)
	for k, n := range kinds {
		tl.Kinds = append(tl.Kinds, pktIssueStat{Kind: k, Count: n})
	}
	sort.Slice(tl.Kinds, func(i, j int) bool { return tl.Kinds[i].Count > tl.Kinds[j].Count })
	for _, s := range d.Streams {
		label := fmt.Sprintf("#%d %s → %s", s.Index, s.Client, s.Server)
		if s.RoleLabel != "" && s.RoleLabel != "MySQL" {
			label += " · " + s.RoleLabel
		}
		if s.User != "" {
			label += " (" + s.User + ")"
		}
		if s.TLS {
			label += " TLS"
		}
		tl.Streams = append(tl.Streams, pktStreamBrief{Index: s.Index, Client: s.Client, Server: s.Server, Label: label})
	}
	if len(sel) == 0 {
		return tl
	}

	n := q.Buckets
	span := last - first
	buckets := make([]pktTimeBucket, n)
	for i := range buckets {
		buckets[i].TS = first + span*float64(i)/float64(n)
	}
	for _, p := range sel {
		idx := 0
		if span > 0 {
			idx = int((p.TSUnix - first) / span * float64(n))
			if idx >= n {
				idx = n - 1
			}
			if idx < 0 {
				idx = 0
			}
		}
		b := &buckets[idx]
		if b.Count == 0 || p.No < b.FirstNo {
			b.FirstNo = p.No
		}
		if p.No > b.LastNo {
			b.LastNo = p.No
		}
		b.Count++
		b.Bytes += p.FrameLen
		if p.Command == "COM_QUERY" || p.Command == "COM_STMT_EXECUTE" || p.Command == "COM_STMT_PREPARE" {
			b.Queries++
		}
		for _, is := range p.Issues {
			if pktSevereIssues[pktIssueKind(is)] || (p.ErrCode != 0 && p.Expected == "") {
				b.Errors++
			} else {
				b.Warnings++
			}
		}
	}
	tl.Buckets = buckets
	return tl
}

// handlePktPacket returns one packet with its bytes, for the detail panel: the
// decoded fields, a hex dump, and the printable payload.
func (a *App) handlePktPacket(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	d := c.snapshot()
	if d == nil {
		writeErr(w, http.StatusConflict, "capture is not decoded yet")
		return
	}
	no := atoiDef(r.PathValue("no"), 0)
	var p *pktPacket
	for i := range d.Packets {
		if d.Packets[i].No == no {
			p = &d.Packets[i]
			break
		}
	}
	if p == nil {
		writeErr(w, http.StatusNotFound, "no such packet in this capture")
		return
	}
	c.mu.Lock()
	raw := c.raw
	if p.tap >= 0 && p.tap < len(c.Taps) && c.Taps[p.tap].raw != nil {
		raw = c.Taps[p.tap].raw
	}
	c.mu.Unlock()
	frame := []byte(nil)
	if p.off >= 0 && p.off+p.cap <= len(raw) {
		frame = raw[p.off : p.off+p.cap]
	}
	var stream *pktStream
	for i := range d.Streams {
		if d.Streams[i].Index == p.Stream {
			stream = &d.Streams[i]
			break
		}
	}
	// Secrets (passwords, scrambles) are masked in the hex dump unless the request
	// asks for the original bytes with reveal=1 (pktsecret.go).
	if r.URL.Query().Get("reveal") != "1" {
		frame = pktMaskFrame(frame, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"packet": p,
		"stream": stream,
		"hex":    pktHexDump(frame),
		// The statement to open in the Database Explorer, when the packet carries one.
		"statement": dexInPacket(p),
		"bytes":     len(frame),
	})
}

// pktHexDump renders bytes the way `tcpdump -x` and every hex editor do: offset,
// hex, ASCII. Capped so one enormous frame cannot dominate a response.
func pktHexDump(b []byte) string {
	const max = 8192
	truncated := false
	if len(b) > max {
		b, truncated = b[:max], true
	}
	var sb strings.Builder
	for i := 0; i < len(b); i += 16 {
		end := i + 16
		if end > len(b) {
			end = len(b)
		}
		fmt.Fprintf(&sb, "%04x  ", i)
		for j := i; j < i+16; j++ {
			if j < end {
				fmt.Fprintf(&sb, "%02x ", b[j])
			} else {
				sb.WriteString("   ")
			}
			if j == i+7 {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(" |")
		for j := i; j < end; j++ {
			if b[j] >= 0x20 && b[j] < 0x7f {
				sb.WriteByte(b[j])
			} else {
				sb.WriteByte('.')
			}
		}
		sb.WriteString("|\n")
	}
	if truncated {
		sb.WriteString("… frame truncated for display\n")
	}
	return sb.String()
}

// snapshot returns the decode, or nil when the capture is not ready.
func (c *pktCapture) snapshot() *pktDecoded {
	c.mu.Lock()
	d, rehydrate := c.decoded, c.decoded == nil && c.State == "ready" && c.Stored
	c.mu.Unlock()
	if !rehydrate {
		return d
	}
	// A kept capture that is no longer in memory: decode it again from its files, and
	// count it as the newest in memory so it is not the next one dropped.
	if err := pktRehydrate(c); err != nil {
		log.Printf("packets: reopen capture %s: %v", c.ID, err)
		return nil
	}
	pktCaptures.Lock()
	for i, id := range pktCaptures.order {
		if id == c.ID {
			pktCaptures.order = append(append(pktCaptures.order[:i:i], pktCaptures.order[i+1:]...), id)
			break
		}
	}
	pktCaptures.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.decoded
}

// ---------------------------------------------------------------- download / upload

// handlePktDownload serves the raw pcap, so a capture can be finished in Wireshark.
// Everything this tool shows is derived from this file — handing it over is the
// honest way to end an analysis it cannot complete.
func (a *App) handlePktDownload(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	c.snapshot() // a kept capture's files are read back first
	c.mu.Lock()
	raw, name, ext, ctype := c.raw, c.Label, ".pcap", "application/vnd.tcpdump.pcap"
	// A capture of several taps: ?tap=t2 is that tap's file as it came off the node;
	// without it, all of them as one pcapng file with an interface per tap.
	if len(c.Taps) > 1 {
		if id := r.URL.Query().Get("tap"); id != "" {
			if t := c.tapByID(id); t != nil && t.raw != nil {
				raw, name = t.raw, t.Label
			}
		} else {
			raw, ext, ctype = pktWritePCAPNG(c.Taps), ".pcapng", "application/x-pcapng"
		}
	}
	c.mu.Unlock()
	if len(raw) == 0 {
		writeErr(w, http.StatusConflict, "capture has no bytes yet")
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", pktFileName(name)+"-"+c.ID+ext))
	w.Write(raw)
}

// handlePktUpload decodes a pcap the user already has — the mock's "Upload
// PCAP/TCPDUMP" button. Same decoder, so a file from a production server outside
// dbcanvas reads exactly like one captured here.
func (a *App) handlePktUpload(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "expected a multipart upload with a 'file' part")
		return
	}
	// Several files together are one capture with a tap each (pkttaps.go): captures of
	// one moment taken on different hosts, read as one.
	if files := r.MultipartForm.File["file"]; len(files) > 1 {
		a.pktUploadTaps(w, r, files)
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "missing 'file' part")
		return
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, pktMaxCapBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "could not read the upload")
		return
	}
	if len(buf) > pktMaxCapBytes {
		writeErr(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("capture is over the %s limit", pktBytes(pktMaxCapBytes)))
		return
	}
	// Which protocol the capture holds. "auto" (or nothing) leaves it to
	// pktSniffEngine, which reads the answer out of the bytes; the port's default
	// then follows whatever was chosen or asked for.
	engine := strings.ToLower(strings.TrimSpace(r.FormValue("engine")))
	switch engine {
	case pktEngineMySQL, pktEnginePostgres, pktEngineMongoDB, pktEngineValkey:
	default:
		engine = ""
	}
	// The port's default follows the protocol, so it cannot be chosen until the protocol
	// is known: defaulting to 3306 and then sniffing would hand the decoder a MySQL port
	// for a PostgreSQL capture, and the port is what decides which end is the server.
	sniffed := engine
	if sniffed == "" {
		sniffed = pktSniffEngine(buf, 0)
	}
	defPort := 3306
	switch sniffed {
	case pktEnginePostgres:
		defPort = pgClientPort
	case pktEngineMongoDB:
		defPort = mongoClientPort
	case pktEngineValkey:
		defPort = valkeyClientPort
	}
	port := pktClamp(atoiDef(r.FormValue("port"), 0), 1, 65535, defPort)

	// An optional MySQL error log, uploaded with the capture so the two can be read
	// together. Its absence is normal, not an error.
	var logEntries []pktLogEntry
	logName := ""
	if lf, lhdr, lerr := r.FormFile("log"); lerr == nil {
		defer lf.Close()
		lb, rerr := io.ReadAll(io.LimitReader(lf, pktMaxLogBytes+1))
		switch {
		case rerr != nil:
			writeErr(w, http.StatusBadRequest, "could not read the uploaded server log")
			return
		case len(lb) > pktMaxLogBytes:
			writeErr(w, http.StatusRequestEntityTooLarge,
				fmt.Sprintf("server log is over the %s limit", pktBytes(pktMaxLogBytes)))
			return
		}
		// The engine chosen for the capture also decides how the log is read; when
		// the capture is on "auto", the log is sniffed on its own (the two formats
		// look nothing alike).
		logEntries, logName = pktParseServerLog(lb, engine), lhdr.Filename
		if len(logEntries) == 0 {
			writeErr(w, http.StatusBadRequest,
				"no server-log records were recognised in "+lhdr.Filename+
					" — expected MySQL lines like \"2026-08-03T19:19:01.501234Z 12 [Note] [MY-010914] [Server] …\""+
					", PostgreSQL lines like \"2026-08-04 06:15:44.142 UTC [2948] ERROR:  …\","+
					" or MongoDB JSON lines like {\"t\":{\"$date\":\"…\"},\"s\":\"I\",\"c\":\"NETWORK\",\"id\":22943,…}")
			return
		}
	}

	c := &pktCapture{
		ID: qrNewID(), Label: hdr.Filename, Source: "upload", Engine: engine, Port: port,
		State: "decoding", Start: time.Now().UTC().Format(time.RFC3339), mu: &sync.Mutex{},
		Command:  fmt.Sprintf("(uploaded %s, decoded with server port %d)", hdr.Filename, port),
		LogFile:  logName,
		LogCount: len(logEntries),
	}
	c.logEntries = logEntries
	pktRemember(c)
	c.finish(buf, port, nil, engine)
	if c.State == "error" {
		writeErr(w, http.StatusBadRequest, c.Error)
		return
	}
	writeJSON(w, http.StatusCreated, c.public())
}

// ---------------------------------------------------------------- helpers

// pktClamp bounds a value, substituting def for anything at or below zero.
// (benchmark.go has a three-argument clampInt; this one carries the default.)
func pktClamp(v, lo, hi, def int) int {
	if v <= 0 {
		v = def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func atoiDef(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}
