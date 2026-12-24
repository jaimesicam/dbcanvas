package main

import (
	"strings"
	"testing"
)

// TestKillDrillFinishes: a killed node still counts as running, so its menu offers Restart and not
// Start. Every step of the drill must tick from that, and from a node brought back outside
// DBCanvas, but not while it is down.
func TestKillDrillFinishes(t *testing.T) {
	inFrame := map[string]bool{"n1": true, "n2": true, "n3": true}
	for _, tc := range []struct{ topo, action string }{
		{"patroni", "pg-01 restarted"}, {"patroni", "pg-01 started"}, {"patroni", ""},
		{"mongo", "pg-01 restarted"}, {"gr", "pg-01 restarted"}, {"galera", "pg-01 restarted"}, {"galera", ""},
	} {
		up := func(role string) swState {
			if tc.topo == "galera" {
				return swState{Role: "member", State: "Synced"}
			}
			return swState{Role: map[string]string{"replica": map[bool]string{true: "replica", false: "secondary"}[tc.topo == "patroni"], "primary": "primary"}[role]}
		}
		at := func(id string, s swState) swState { s.NodeID = id; return s }
		d := &drill{Kind: "kill-primary", TopoKind: tc.topo, NodeID: "n1", StartedAt: 100, Steps: make([]drillStep, 5)}
		done := func() (n int) {
			for _, s := range d.Steps {
				if s.Done {
					n++
				}
			}
			return n
		}
		old := liveAlert{NodeID: "n3", OpenedAt: 50} // open since before the drill
		down := liveAlert{NodeID: "n1", OpenedAt: 110}
		events := []liveEvent{{At: 110, Kind: "alert", NodeID: "n1", Title: "pg-01 is not running"}}
		dead := []swState{at("n1", swState{Down: true, Err: "not running"}), at("n2", up("primary")), at("n3", up("replica"))}
		d.eval(events, []liveAlert{old, down}, inFrame, dead, 140)
		if done() != 2 {
			t.Errorf("%s: %d steps done while the node is down, want 2: %+v", tc.topo, done(), d.Steps)
		}
		if tc.action != "" {
			events = append([]liveEvent{{At: 200, Kind: "action", NodeID: "n1", Title: tc.action}}, events...)
			d.eval(events, []liveAlert{old, down}, inFrame, dead, 201)
			if done() != 3 || !d.Steps[2].Done {
				t.Errorf("%s after %q: %d steps done, want 3: %+v", tc.topo, tc.action, done(), d.Steps)
			}
		}
		back := []swState{at("n1", up("replica")), dead[1], dead[2]}
		d.eval(events, []liveAlert{old, down}, inFrame, back, 230)
		if done() != 4 || d.EndedAt != 0 {
			t.Errorf("%s after %q, node back: %d steps done, want 4: %+v", tc.topo, tc.action, done(), d.Steps)
		}
		d.eval(events, []liveAlert{old}, inFrame, back, 260)
		if d.EndedAt != 260 {
			t.Errorf("%s after %q: the drill did not end: %+v", tc.topo, tc.action, d.Steps)
		}
	}
}

func TestStopReplicationDrillFinishes(t *testing.T) {
	d := &drill{Kind: "stop-replication", TopoKind: "mysql", NodeID: "n2", StartedAt: 100, Steps: make([]drillStep, 4)}
	inFrame := map[string]bool{"n1": true, "n2": true}
	events := []liveEvent{{At: 120, Kind: "alert", NodeID: "n2"}}
	alert := []liveAlert{{NodeID: "n2", OpenedAt: 120}}
	d.eval(events, alert, inFrame, []swState{{NodeID: "n2", Role: "replica", Problems: []string{"SQL thread stopped"}}}, 130)
	if !d.Steps[0].Done || d.Steps[1].Done {
		t.Errorf("with replication stopped: %+v", d.Steps)
	}
	d.eval(events, nil, inFrame, []swState{{NodeID: "n2", Role: "replica"}}, 160)
	if d.EndedAt != 160 {
		t.Errorf("the drill did not end: %+v", d.Steps)
	}
}

// A replica that came back on an idle cluster has received nothing since: its receive position is the
// start of the segment, behind what it replayed. That is caught up, not a lag that grows for ever.
func TestReplicaLagAfterReconnect(t *testing.T) {
	for name, q := range map[string]string{"live": liveProbePG, "kubernetes": k8sDBScripts["pg"].script} {
		if !strings.Contains(q, "pg_last_wal_receive_lsn() <= pg_last_wal_replay_lsn()") {
			t.Errorf("%s: a replica with nothing new to receive is not counted as caught up", name)
		}
	}
}
