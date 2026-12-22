package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func pktCoreTestCapture(ring *pktRing) *pktCapture {
	c := &pktCapture{ID: "cap-1", mu: &sync.Mutex{}, ring: ring,
		Taps: []*pktTap{
			{ID: "t1", Label: "proxysql-1", Source: "node", StackID: 3, NodeID: "proxy-1", NodeType: "proxysql"},
			{ID: "t2", Label: "ps-01", Source: "node", StackID: 3, NodeID: "ps-01", NodeType: "mysql"},
			{ID: "t3", Label: "ps-02", Source: "node", StackID: 3, NodeID: "ps-02", NodeType: "mysql"},
		}}
	if ring != nil {
		c.Recorder = &pktRecorderInfo{Ring: *ring, State: "armed"}
	}
	return c
}

func TestPktCoreAtHitCheckAndTap(t *testing.T) {
	if err := pktCoreAtHitCheck(pktCoreTestCapture(&pktRing{Seconds: 30})); err != nil {
		t.Errorf("a ring without a core: %v", err)
	}
	if err := pktCoreAtHitCheck(pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true})); err != nil {
		t.Errorf("a ring with a core: %v", err)
	}
	c := pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true, CoreNode: &pktNodeRef{NodeID: "proxy-1"}})
	if err := pktCoreAtHitCheck(c); err == nil || !strings.Contains(err.Error(), "proxy-1 is not one") {
		t.Errorf("a core of the proxy: %v", err)
	}
	if err := pktCoreAtHitCheck(pktCoreTestCapture(&pktRing{Seconds: 30, CoreNode: &pktNodeRef{NodeID: "ps-01"}})); err == nil {
		t.Error("coreNode without coreAtHit accepted")
	}
	none := pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true})
	none.Taps = none.Taps[:1]
	if err := pktCoreAtHitCheck(none); err == nil || !strings.Contains(err.Error(), "taps none") {
		t.Errorf("no server tapped: %v", err)
	}
	// The hit's tap when it is a server, else the first server; the ring's node first of all.
	c = pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true})
	if tp := pktCoreTap(c, "t3"); tp == nil || tp.NodeID != "ps-02" {
		t.Errorf("hit on t3: %+v", tp)
	}
	if tp := pktCoreTap(c, "t1"); tp == nil || tp.NodeID != "ps-01" {
		t.Errorf("hit on the proxy: %+v", tp)
	}
	c = pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true, CoreNode: &pktNodeRef{StackID: 3, NodeID: "ps-02"}})
	if tp := pktCoreTap(c, "t2"); tp == nil || tp.NodeID != "ps-02" {
		t.Errorf("the ring's node: %+v", tp)
	}
}

// The take at a hit: once per recording, recorded so the core names the capture and the capture
// the core.
func TestPktCoreAtHitTakes(t *testing.T) {
	withQRLinkDir(t)
	oldTake, oldCollect := pktCoreTake, pktCoreCollect
	t.Cleanup(func() { pktCoreTake, pktCoreCollect = oldTake, oldCollect })
	var mu sync.Mutex
	takes := 0
	pktCoreTake = func(a *App, ctx context.Context, stackID int64, nodeID, engine string) (string, map[string]any, error) {
		mu.Lock()
		takes++
		mu.Unlock()
		if nodeID != "ps-01" || engine != "mysql" {
			t.Errorf("took %s (%s)", nodeID, engine)
		}
		return "/var/crash/core.mysqld.4242.1797927000", map[string]any{"ok": true, "writer": map[string]any{"paused_s": 1.2}}, nil
	}
	pktCoreCollect = func(a *App, t qrFaultTarget, core string) (bool, string) {
		return true, "/coredumps/dbcanvas/lab-ps-01/cores"
	}
	c := pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true, Rearm: true, MaxHits: 3})
	app := &App{}
	hit := pktRecorderHit{Trigger: 0, TS: float64(time.Now().Add(-2*time.Second).UnixMilli()) / 1000, What: "MySQL error 1213 (deadlock)", Tap: "t2"}
	c.ringFire(hit, pktNow())
	app.pktCoreAtHit(c, hit)
	var hc pktHitCore
	for i := 0; i < 200; i++ {
		c.mu.Lock()
		hc = *c.Recorder.Core
		c.mu.Unlock()
		if hc.State != "taking" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if hc.State != "taken" || hc.NodeID != "ps-01" || hc.Hit != 1 || hc.AfterMs < 1500 || hc.CoreName != "core.mysqld.4242.1797927000" {
		t.Fatalf("core at the hit: %+v", hc)
	}
	// A second hit takes no second core.
	c.ringFire(hit, pktNow())
	app.pktCoreAtHit(c, hit)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if takes != 1 {
		t.Errorf("%d takes", takes)
	}
	mu.Unlock()
	l := coreQRLinkFor("/coredumps/dbcanvas/lab-ps-01/cores", "core.mysqld.4242.1797927000")
	if l == nil || l.Source != coreLinkPackets || l.CaptureID != "cap-1" ||
		!strings.HasPrefix(l.Text, `Taken at the Packets hit "MySQL error 1213 (deadlock)" (capture cap-1), `) || !strings.HasSuffix(l.Text, "a live core of ps-01") {
		t.Fatalf("the core's record: %+v", l)
	}
	pub := c.public()
	app.pktCoreIDFill(&pub)
	if pub.Recorder.Core == c.Recorder.Core {
		t.Error("serving changed the capture's own record")
	}
}

func TestPktCoreAtHitFailure(t *testing.T) {
	oldTake := pktCoreTake
	t.Cleanup(func() { pktCoreTake = oldTake })
	pktCoreTake = func(a *App, ctx context.Context, stackID int64, nodeID, engine string) (string, map[string]any, error) {
		return "", nil, context.DeadlineExceeded
	}
	c := pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true})
	(&App{}).pktCoreAtHit(c, pktRecorderHit{TS: pktNow(), Tap: "t1"})
	for i := 0; i < 200; i++ {
		c.mu.Lock()
		st := c.Recorder.Core.State
		c.mu.Unlock()
		if st != "taking" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Recorder.Core.State != "failed" || !strings.Contains(c.Recorder.Core.Message, "no core of ps-01") || len(c.Recorder.Notes) != 1 {
		t.Errorf("failure: %+v %q", c.Recorder.Core, c.Recorder.Notes)
	}
}
