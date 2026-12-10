package core

import (
	"context"
	"testing"
)

// Several dials on the same member become one request for it; a member only one
// dial touches gets only that; stopping a dial withdraws its part.
func TestConditionsMerge(t *testing.T) {
	c := newConditions()
	lat := c.start("netlat", Params{"ms": 100, "jitter": 10}, []string{"db2", "db3"}, 60)
	c.start("netloss", Params{"loss": 5}, []string{"db3"}, 300)
	c.start("diskw", Params{"wmb": 5}, []string{"db2"}, 120)

	got := map[string]Desired{}
	for _, d := range c.desired() {
		got[d.Member] = d
	}
	db2, db3 := got["db2"], got["db3"]
	if db2.Net == nil || db2.Net.LatencyMS != 100 || db2.Net.JitterMS != 10 || db2.Net.LossPct != 0 {
		t.Errorf("db2 net %+v", db2.Net)
	}
	if db2.Disk == nil || db2.Disk.WriteMBps != 5 {
		t.Errorf("db2 disk %+v", db2.Disk)
	}
	if db3.Net == nil || db3.Net.LatencyMS != 100 || db3.Net.LossPct != 5 || db3.Disk != nil {
		t.Errorf("db3 %+v %+v", db3.Net, db3.Disk)
	}
	// The earliest hold of the dials on a member is the one in force.
	if db3.Until > got["db3"].Until || db3.Until == 0 {
		t.Errorf("db3 until %d", db3.Until)
	}
	lat.Stop(context.Background())
	for _, d := range c.desired() {
		if d.Net != nil && d.Net.LatencyMS != 0 {
			t.Errorf("%s still has latency after the dial stopped", d.Member)
		}
	}
}

// Until DBCanvas has polled, every network and disk dial is unavailable and says why.
func TestConditionsNeedDBCanvas(t *testing.T) {
	c := newConditions()
	for _, d := range c.Dials() {
		if d.Available || d.Why == "" {
			t.Errorf("%s available before DBCanvas connected", d.ID)
		}
	}
	c.sync(Caps{Net: true, Disk: false, DiskWhy: "cgroup v1"}, nil)
	for _, d := range c.Dials() {
		wantAvail := d.Group == groupNet
		if d.Available != wantAvail {
			t.Errorf("%s available %v, want %v", d.ID, d.Available, wantAvail)
		}
		if d.Group == groupDisk && d.Why != "cgroup v1" {
			t.Errorf("%s why %q", d.ID, d.Why)
		}
	}
}

// Process faults travel with the member's other conditions, and a DBCanvas
// that does not apply them leaves the dials unavailable with the reason.
func TestProcessConditions(t *testing.T) {
	c := newConditions()
	c.start("freeze", Params{"hold": 15}, []string{"db1"}, 15)
	c.start("cpulimit", Params{"cpus": 0.25}, []string{"db1", "db2"}, 60)
	c.start("memlimit", Params{"mb": 256}, []string{"db2"}, 60)
	got := map[string]Desired{}
	for _, d := range c.sync(Caps{Net: true, Disk: true, Proc: true, Limits: true}, nil) {
		got[d.Member] = d
	}
	if p := got["db1"].Proc; p == nil || !p.Freeze || p.CPUs != 0.25 || p.MemoryMB != 0 {
		t.Errorf("db1 %+v", got["db1"].Proc)
	}
	if p := got["db2"].Proc; p == nil || p.Freeze || p.CPUs != 0.25 || p.MemoryMB != 256 {
		t.Errorf("db2 %+v", got["db2"].Proc)
	}
	c.sync(Caps{Net: true, Disk: true}, nil)
	for _, d := range c.Dials() {
		if condKind(d.ID) == "proc" || condKind(d.ID) == "limits" {
			if d.Available || d.Why == "" {
				t.Errorf("%s offered by a DBCanvas that cannot apply it", d.ID)
			}
		}
	}
}

// A crash travels as Proc.Kill, and a DBCanvas that cannot apply it leaves the
// dial unavailable even when it freezes and limits.
func TestKillCondition(t *testing.T) {
	c := newConditions()
	c.start("kill", Params{"hold": 30}, []string{"db1"}, 30)
	ds := c.sync(Caps{Proc: true, Limits: true, Kill: true}, nil)
	if len(ds) != 1 || ds[0].Proc == nil || !ds[0].Proc.Kill || ds[0].Proc.Freeze {
		t.Fatalf("desired %+v", ds)
	}
	c.sync(Caps{Proc: true, Limits: true}, nil)
	for _, d := range c.Dials() {
		if d.ID == "kill" && (d.Available || d.Why == "") {
			t.Errorf("kill offered by a DBCanvas that cannot crash: %+v", d)
		}
		if d.ID == "freeze" && !d.Available {
			t.Errorf("freeze should stay available: %s", d.Why)
		}
	}
}
