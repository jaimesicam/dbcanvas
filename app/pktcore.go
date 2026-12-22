package main

// pktcore.go — a core of the server at a flight recorder's hit (core dump spec section 3, "At a
// moment"; Packets spec 7.7).
//
// A ring with coreAtHit takes a live core of a tapped database server when a trigger fires: the same take as Take a core's live core (the probe, then DBCanvas's core writer via the
// collector; gcore only where python3 is missing; never an abort, never left stopped), collected
// for the analyzer the usual way. The take is recorded as the Query Runner's are (coreqrlink.go,
// source "packets"), so the core's Overview says "Taken at the Packets hit … (capture …)", and the
// capture's recorder.cores names each core, by its Core dump id once an analysis client lists it
// (recorder.core is the latest of them). A re-arming recorder takes one core per hit, up to
// pktCoresMax per recording, and none while the previous take is still running: a core pauses the
// server, and a take at every hit of a busy trigger would change what the next hits record.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// pktCoresMax is how many cores a recording takes at its hits.
const pktCoresMax = 3

// pktHitCore is the core taken at a hit, as the capture shows it.
type pktHitCore struct {
	State   string  `json:"state"` // taking | taken | failed
	StackID int64   `json:"stackId"`
	NodeID  string  `json:"nodeId"`
	Label   string  `json:"label"`
	Hit     int     `json:"hit"`               // the hit it was taken at, from 1
	HitTS   float64 `json:"hitTs"`             // epoch seconds
	At      string  `json:"at,omitempty"`      // when the core was written
	AfterMs int64   `json:"afterMs,omitempty"` // how long after the hit
	Path    string  `json:"path,omitempty"`    // on the node
	// Where the collection puts it, and its {core} id once an analysis client lists it (filled
	// when the capture is served).
	CoreDir  string `json:"coreDir,omitempty"`
	CoreName string `json:"coreName,omitempty"`
	CoreID   string `json:"coreId,omitempty"`
	Message  string `json:"message,omitempty"`
}

// pktCoreTap picks the tap a core is taken of: the ring's coreNode, else the hit's tap when it is a
// database server, else the first tapped server. nil when there is none.
func pktCoreTap(c *pktCapture, hitTap string) *pktTap {
	ring := c.ring
	if ring == nil {
		return nil
	}
	server := func(t *pktTap) bool {
		return t.Source != "upload" && t.NodeID != "" && coreTakeEngine(t.NodeType) != ""
	}
	if n := ring.CoreNode; n != nil && n.NodeID != "" {
		for _, t := range c.Taps {
			if t.NodeID == n.NodeID && (n.StackID == 0 || t.StackID == n.StackID) && server(t) {
				return t
			}
		}
		return nil
	}
	for _, t := range c.Taps {
		if t.ID == hitTap && server(t) {
			return t
		}
	}
	for _, t := range c.Taps {
		if server(t) {
			return t
		}
	}
	return nil
}

// pktCoreAtHitCheck refuses a ring that asks for a core no tap can give. Called by
// pktRecorderStart, before any tap starts.
func pktCoreAtHitCheck(c *pktCapture) error {
	if c.ring == nil || (!c.ring.CoreAtHit && c.ring.CoreNode == nil) {
		return nil
	}
	if !c.ring.CoreAtHit {
		return fmt.Errorf("ring: coreNode is the server a core is taken of at the hit; set coreAtHit too")
	}
	if pktCoreTap(c, "") == nil {
		if n := c.ring.CoreNode; n != nil && n.NodeID != "" {
			return fmt.Errorf("ring: a core at the hit is taken of a database server this capture taps; %s is not one", n.NodeID)
		}
		return fmt.Errorf("ring: a core at the hit is taken of a database server, and this capture taps none (MySQL, PXC, PostgreSQL, MongoDB, Valkey)")
	}
	return nil
}

// pktCoreAtHit starts the take at a hit: one per hit, up to pktCoresMax per recording, and none
// while the previous take is still running (a note says why a hit has none).
func (a *App) pktCoreAtHit(c *pktCapture, h pktRecorderHit) {
	c.mu.Lock()
	if c.ring == nil || !c.ring.CoreAtHit || c.Recorder == nil {
		c.mu.Unlock()
		return
	}
	hit := len(c.Recorder.Hits)
	cores := c.Recorder.Cores
	if len(cores) == 0 && c.Recorder.Core != nil {
		cores = []pktHitCore{*c.Recorder.Core} // a capture stored before cores
	}
	skip := ""
	for _, x := range cores {
		if x.Hit == hit {
			c.mu.Unlock()
			return // this hit has its core
		}
		if x.State == "taking" {
			skip = fmt.Sprintf("no core at hit %d: the core of hit %d was still being taken", hit, x.Hit)
		}
	}
	if skip == "" && len(cores) >= pktCoresMax {
		skip = fmt.Sprintf("no core at hit %d: a recording takes at most %d cores", hit, pktCoresMax)
	}
	if skip != "" {
		c.mu.Unlock()
		c.recNote(skip)
		return
	}
	t := pktCoreTap(c, h.Tap)
	if t == nil {
		pktCoreSetLocked(c, pktHitCore{State: "failed", Hit: hit, HitTS: h.TS, Message: "no tapped node is a database server"})
		c.mu.Unlock()
		return
	}
	hc := pktHitCore{State: "taking", StackID: t.StackID, NodeID: t.NodeID, Label: t.Label, Hit: hit, HitTS: h.TS,
		Message: "taking a live core of " + t.Label}
	pktCoreSetLocked(c, hc)
	engine := coreTakeEngine(t.NodeType)
	c.mu.Unlock()
	go a.pktTakeCore(c, hc, engine, h)
}

// pktCoreSetLocked puts a hit's core record in recorder.cores, in place of the one of the same
// hit, and makes recorder.core the latest. Neither is changed in place: public() copies the
// recorder shallowly. Called with c.mu held.
func pktCoreSetLocked(c *pktCapture, hc pktHitCore) {
	rec := c.Recorder
	if rec == nil {
		return
	}
	old := rec.Cores
	if len(old) == 0 && rec.Core != nil {
		old = []pktHitCore{*rec.Core}
	}
	cores := make([]pktHitCore, 0, len(old)+1)
	done := false
	for _, x := range old {
		if x.Hit == hc.Hit && !done {
			x, done = hc, true
		}
		cores = append(cores, x)
	}
	if !done {
		cores = append(cores, hc)
	}
	sort.SliceStable(cores, func(i, j int) bool { return cores[i].Hit < cores[j].Hit })
	last := cores[len(cores)-1]
	rec.Cores, rec.Core = cores, &last
}

// pktCoreSet records a hit's core (pktCoreSetLocked) and keeps it on disk when the capture is.
func pktCoreSet(c *pktCapture, hc pktHitCore) {
	c.mu.Lock()
	pktCoreSetLocked(c, hc)
	stored := c.Stored
	c.mu.Unlock()
	if stored {
		if root := pktStoreDir(); root != "" && pktSafeName.MatchString(c.ID) {
			if b, err := json.Marshal(c.public()); err == nil {
				_ = pktWriteAtomic(filepath.Join(root, c.ID, "capture.json"), b)
			}
		}
	}
}

// pktCoreTake is the take itself; a variable for the tests. It returns the core's path on the node
// and the writer's answer.
var pktCoreTake = func(a *App, ctx context.Context, stackID int64, nodeID, engine string) (string, map[string]any, error) {
	out, err := a.coreNodeScript(ctx, stackID, nodeID, coreScriptEnv(engine, "live", 0)+coreProbeScript, time.Minute)
	if err != nil {
		return "", nil, fmt.Errorf("look at the node: %v", err)
	}
	kv, est := coreParseProbe(out)
	if kv["python"] != "1" && kv["gcore"] != "1" {
		return "", nil, fmt.Errorf("neither python3 (for the core writer) nor gdb (gcore) is on the node")
	}
	var need, free int64
	if v, ok := est["estimate_bytes"].(float64); ok {
		need = int64(v)
	}
	if kb, err := strconv.ParseInt(kv["free"], 10, 64); err == nil {
		free = kb << 10
	}
	if need > 0 && free > 0 && free < need+(256<<20) {
		return "", nil, fmt.Errorf("not enough space in %s: the core needs about %s, %s is free", coreTakeDir, humanBytes(float64(need)), humanBytes(float64(free)))
	}
	target, _ := strconv.Atoi(kv["target"])
	out, err = a.coreNodeScript(ctx, stackID, nodeID, coreScriptEnv(engine, "live", target)+coreLiveScript, coreTakeTimeout)
	res := coreLastJSON(out)
	if err == nil && res["ok"] != true {
		err = fmt.Errorf("%v", res["error"])
	}
	if err != nil {
		return "", nil, err
	}
	core, _ := res["core"].(string)
	return core, res, nil
}

// pktCoreCollect starts the collection of the core: whether it started, and where to. A variable
// for the tests.
var pktCoreCollect = func(a *App, t qrFaultTarget, core string) (bool, string) {
	if !coreSafePath.MatchString(core) || !a.qrCollectCore(t, core) {
		return false, ""
	}
	return true, a.qrCollectDir(t)
}

func (a *App) pktTakeCore(c *pktCapture, hc pktHitCore, engine string, h pktRecorderHit) {
	ctx, cancel := context.WithTimeout(context.Background(), coreTakeTimeout+2*time.Minute)
	defer cancel()
	core, res, err := pktCoreTake(a, ctx, hc.StackID, hc.NodeID, engine)
	now := time.Now().UTC()
	if err != nil {
		hc.State, hc.Message = "failed", "no core of "+hc.Label+": "+lastLines(err.Error(), 300)
		pktCoreSet(c, hc)
		c.recNote(hc.Message)
		return
	}
	hc.State, hc.Path, hc.At = "taken", core, now.Format(time.RFC3339)
	if h.TS > 0 {
		hc.AfterMs = now.UnixMilli() - int64(h.TS*1000)
	}
	hc.Message = coreLiveMessage(core, res["writer"])
	t := qrFaultTarget{stackID: hc.StackID, nodeID: hc.NodeID, engine: engine, label: hc.Label}
	collecting, dir := pktCoreCollect(a, t, core)
	if collecting {
		hc.CoreDir, hc.CoreName = dir, coreQRCoreName(core)
		hc.Message += "; it is being collected for the Core dump page"
	}
	recordCoreQRLink(coreQRLink{Source: coreLinkPackets, Kind: "gcore", Server: hc.Label, At: now, StackID: hc.StackID, NodeID: hc.NodeID,
		CorePath: core, CoreDir: hc.CoreDir, CaptureID: c.ID, Hit: hc.Hit, HitWhat: h.What, AfterHitMs: hc.AfterMs})
	pktCoreSet(c, hc)
}

const pktCoreNotCollected = "; it was not collected: collect it from the node's cores on the Core dump page"

// pktCoreIDFill names each core taken at a hit by its Core dump id, once an analysis client
// lists it (or its collection is recorded): the capture's link to the core's Overview.
func (a *App) pktCoreIDFill(pub *pktCapture) {
	if pub.Recorder == nil || pub.Recorder.Core == nil {
		return
	}
	fill := func(hc pktHitCore) pktHitCore {
		if hc.CoreID == "" && hc.CoreDir != "" {
			hc.CoreID = a.coreIDForDir(hc.CoreDir, hc.CoreName)
		}
		if hc.State == "taken" && hc.CoreDir == "" && !strings.HasSuffix(hc.Message, pktCoreNotCollected) {
			hc.Message += pktCoreNotCollected
		}
		return hc
	}
	hc := fill(*pub.Recorder.Core)
	pub.Recorder.Core = &hc
	if len(pub.Recorder.Cores) > 0 {
		cores := make([]pktHitCore, len(pub.Recorder.Cores))
		for i, x := range pub.Recorder.Cores {
			cores[i] = fill(x)
		}
		pub.Recorder.Cores = cores
	}
}
