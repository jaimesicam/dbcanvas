package main

import (
	"fmt"
	"strings"
	"testing"
)

// vsTestGalera builds a Galera member's status over 40 s from per-second deltas.
func vsTestGalera(t *testing.T, f func(i int, v map[string]float64, txt map[string]string)) *vsModel {
	t.Helper()
	tot := map[string]float64{"wsrep_last_committed": 50000, "wsrep_local_cached_downto": 45000}
	var b strings.Builder
	for i := 0; i < 40; i++ {
		v := map[string]float64{"wsrep_last_committed": 30, "wsrep_local_commits": 10, "Com_insert": 10, "Questions": 80}
		txt := map[string]string{"wsrep_local_state_comment": "Synced", "wsrep_cluster_status": "Primary", "wsrep_ready": "ON", "wsrep_connected": "ON"}
		f(i, v, txt)
		rows := []string{"Uptime", fmt.Sprint(3000 + i), "wsrep_cluster_size", "3", "wsrep_flow_control_interval_high", "173"}
		for k, d := range v {
			if strings.HasPrefix(k, "=") { // a level, not a delta
				rows = append(rows, k[1:], fmt.Sprint(d))
				continue
			}
			tot[k] += d
			rows = append(rows, k, fmt.Sprint(tot[k]))
		}
		for _, k := range []string{"wsrep_local_cert_failures", "wsrep_local_bf_aborts", "wsrep_replicated_bytes", "wsrep_received_bytes", "wsrep_flow_control_sent", "wsrep_flow_control_paused_ns", "wsrep_local_cached_downto"} {
			if _, ok := v[k]; !ok {
				rows = append(rows, k, fmt.Sprint(tot[k]))
			}
		}
		if _, ok := v["=wsrep_local_recv_queue"]; !ok {
			rows = append(rows, "wsrep_local_recv_queue", "0")
		}
		for k, s := range txt {
			rows = append(rows, k, s)
		}
		b.WriteString(vsTestSample(rows...))
	}
	return vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(), "2026_12_11_10_00_00-variables": "wsrep_on\tON\n"})
}

// Conflicts at a sustained rate are a warning on the member they happen on.
func TestStatusGaleraConflicts(t *testing.T) {
	m := vsTestGalera(t, func(i int, v map[string]float64, _ map[string]string) {
		if i%2 == 1 {
			v["wsrep_local_cert_failures"], v["wsrep_local_bf_aborts"] = 2, 1
		}
	})
	a := m.Advisors["galeraConflicts"]
	if a.Level != vsWarn || !strings.Contains(a.Headline, "40 certification failures and 20 brute-force aborts") || a.Confidence != "measured" {
		t.Errorf("conflicts: %+v", a)
	}
	m = vsTestGalera(t, func(i int, v map[string]float64, _ map[string]string) {
		if i == 7 {
			v["wsrep_local_cert_failures"] = 2 // one unlucky transaction
		}
	})
	if a := m.Advisors["galeraConflicts"]; a.Level != vsOK {
		t.Errorf("two failures in one second are not a finding: %+v", a)
	}
	if g := m.Advisors["galera"]; !strings.Contains(g.Headline, "33% of the cluster's writes originate here") {
		t.Errorf("share of the writes: %s", g.Headline)
	}
}

// A large write-set is an event on the member it ran on and on the ones that received it;
// the stall it causes names it; and the gcache losing its history is said.
func TestStatusGaleraLargeWriteSet(t *testing.T) {
	m := vsTestGalera(t, func(i int, v map[string]float64, _ map[string]string) {
		switch {
		case i == 15:
			v["wsrep_received_bytes"] = 90 << 20
		case i >= 16 && i <= 19:
			v["Com_insert"], v["wsrep_local_commits"], v["wsrep_last_committed"] = 0, 0, 0
		case i == 20:
			v["wsrep_local_cached_downto"] = 4900 // the cache dropped its older write-sets
		}
	})
	var titles []string
	for _, e := range m.Events {
		titles = append(titles, e.Title)
	}
	all := strings.Join(titles, " | ")
	if !strings.Contains(all, "Large write-set received: 90 MiB") || !strings.Contains(all, "gcache history lost: reach fell from 5.5k write-sets to 610") {
		t.Errorf("events: %s", all)
	}
	ws := m.Advisors["writeStall"]
	if ws.Level != vsWarn && ws.Level != vsCrit {
		t.Fatalf("the stall: %+v", ws)
	}
	if !strings.Contains(ws.Headline, "Large write-set received: 90 MiB") {
		t.Errorf("the stall names its cause: %s", ws.Headline)
	}
	// The member that originated it.
	m = vsTestGalera(t, func(i int, v map[string]float64, _ map[string]string) {
		if i == 15 {
			v["wsrep_replicated_bytes"] = 90 << 20
		}
	})
	found := false
	for _, e := range m.Events {
		found = found || strings.Contains(e.Title, "Large write-set originated here: 90 MiB")
	}
	if !found {
		t.Errorf("origin: %+v", m.Events)
	}
}

// A desynced member with a growing queue is a warning that says it is desynced; flow
// control this member did not send is somebody else's.
func TestStatusGaleraDesyncAndOrigin(t *testing.T) {
	m := vsTestGalera(t, func(i int, v map[string]float64, txt map[string]string) {
		if i >= 10 && i < 30 {
			txt["wsrep_local_state_comment"] = "Donor/Desynced"
			v["=wsrep_local_recv_queue"] = float64((i - 9) * 12)
		}
	})
	g := m.Advisors["galera"]
	if g.Level != vsWarn || !strings.Contains(g.Headline, "not Synced for 20 s") || !strings.Contains(g.Action, "left Synced") {
		t.Errorf("desynced with a growing queue: %+v", g)
	}
	if !strings.Contains(g.Headline, "139% of its limit of 173") {
		t.Errorf("the queue against its limit: %s", g.Headline)
	}
	m = vsTestGalera(t, func(i int, v map[string]float64, _ map[string]string) {
		if i >= 10 && i < 20 {
			v["wsrep_flow_control_paused_ns"] = 9e8 // paused 90% of these seconds, by another member
		}
	})
	g = m.Advisors["galera"]
	if g.Level != vsCrit || !strings.Contains(g.Action, "another member asked for the pauses") {
		t.Errorf("paused by another member: %+v", g)
	}
}
