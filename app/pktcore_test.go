package main

import (
	"context"
	"fmt"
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

// The takes at the hits: one core per hit, none while the last is still being taken, at most
// pktCoresMax per recording; each recorded so the core names the capture and its own hit, and the
// capture each core. recorder.core is the latest, as it was when a recording took one.
func TestPktCoreAtHitTakes(t *testing.T) {
	withQRLinkDir(t)
	oldTake, oldCollect := pktCoreTake, pktCoreCollect
	t.Cleanup(func() { pktCoreTake, pktCoreCollect = oldTake, oldCollect })
	var mu sync.Mutex
	takes := 0
	hold := map[int]chan struct{}{}
	pktCoreTake = func(a *App, ctx context.Context, stackID int64, nodeID, engine string) (string, map[string]any, error) {
		mu.Lock()
		takes++
		n, wait := takes, hold[takes]
		mu.Unlock()
		if wait != nil {
			<-wait
		}
		if nodeID != "ps-01" || engine != "mysql" {
			t.Errorf("took %s (%s)", nodeID, engine)
		}
		return fmt.Sprintf("/var/crash/core.mysqld.4242.179792700%d", n), map[string]any{"ok": true, "writer": map[string]any{"paused_s": 1.2}}, nil
	}
	pktCoreCollect = func(a *App, t qrFaultTarget, core string) (bool, string) {
		return true, "/coredumps/dbcanvas/lab-ps-01/cores"
	}
	c := pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true, Rearm: true, MaxHits: 5})
	app := &App{}
	what := func(i int) string { return fmt.Sprintf("MySQL error 1213 (deadlock) #%d", i) }
	fire := func(i int) {
		hit := pktRecorderHit{Trigger: 0, TS: float64(time.Now().Add(-2*time.Second).UnixMilli()) / 1000, What: what(i), Tap: "t2"}
		c.ringFire(hit, pktNow())
		app.pktCoreAtHit(c, hit)
	}
	settled := func() []pktHitCore {
		for i := 0; i < 300; i++ {
			c.mu.Lock()
			cores := c.Recorder.Cores
			c.mu.Unlock()
			busy := false
			for _, x := range cores {
				busy = busy || x.State == "taking"
			}
			if !busy {
				return cores
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("a take never ended")
		return nil
	}
	fire(1)
	cores := settled()
	if len(cores) != 1 || cores[0].State != "taken" || cores[0].NodeID != "ps-01" || cores[0].Hit != 1 || cores[0].AfterMs < 1500 ||
		cores[0].CoreName != "core.mysqld.4242.1797927001" || *c.Recorder.Core != cores[0] {
		t.Fatalf("core at hit 1: %+v", cores)
	}
	// Hit 2's take is slow: hit 3 comes while it runs and takes none.
	release := make(chan struct{})
	mu.Lock()
	hold[2] = release
	mu.Unlock()
	fire(2)
	fire(3)
	close(release)
	settled()
	fire(4)
	settled()
	fire(5) // the fourth would be one too many
	cores = settled()
	mu.Lock()
	if takes != 3 {
		t.Errorf("%d takes", takes)
	}
	mu.Unlock()
	if len(cores) != 3 || cores[0].Hit != 1 || cores[1].Hit != 2 || cores[2].Hit != 4 || c.Recorder.Core.Hit != 4 {
		t.Fatalf("cores: %+v, core %+v", cores, c.Recorder.Core)
	}
	notes := strings.Join(c.Recorder.Notes, "\n")
	if !strings.Contains(notes, "no core at hit 3: the core of hit 2 was still being taken") || !strings.Contains(notes, "no core at hit 5: a recording takes at most 3 cores") {
		t.Errorf("notes: %q", c.Recorder.Notes)
	}
	for _, x := range cores {
		l := coreQRLinkFor("/coredumps/dbcanvas/lab-ps-01/cores", x.CoreName)
		if l == nil || l.Source != coreLinkPackets || l.CaptureID != "cap-1" || l.Hit != x.Hit || l.HitWhat != what(x.Hit) ||
			!strings.HasSuffix(l.Text, "a live core of ps-01") {
			t.Fatalf("the record of the core of hit %d: %+v", x.Hit, l)
		}
		want := fmt.Sprintf(`Taken at Packets hit %d "%s" (capture cap-1), `, x.Hit, what(x.Hit))
		if x.Hit == 1 {
			want = fmt.Sprintf(`Taken at the Packets hit "%s" (capture cap-1), `, what(1))
		}
		if !strings.HasPrefix(l.Text, want) {
			t.Errorf("text %q, want %q…", l.Text, want)
		}
	}
	pub := c.public()
	app.pktCoreIDFill(&pub)
	if pub.Recorder.Core == c.Recorder.Core || &pub.Recorder.Cores[0] == &c.Recorder.Cores[0] {
		t.Error("serving changed the capture's own record")
	}
	// A capture stored before cores: its one core counts.
	old := pktCoreTestCapture(&pktRing{Seconds: 30, CoreAtHit: true, Rearm: true, MaxHits: 5})
	old.Recorder.Core = &pktHitCore{State: "taking", Hit: 1, Label: "ps-01"}
	old.ringFire(pktRecorderHit{TS: pktNow(), Tap: "t2"}, pktNow())
	old.ringFire(pktRecorderHit{TS: pktNow(), Tap: "t2"}, pktNow())
	app.pktCoreAtHit(old, pktRecorderHit{TS: pktNow(), Tap: "t2"})
	if len(old.Recorder.Cores) != 0 || len(old.Recorder.Notes) != 1 {
		t.Errorf("old record: %+v %q", old.Recorder.Cores, old.Recorder.Notes)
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
