package main

import (
	"fmt"
	"strings"
	"testing"
)

// Semi-synchronous replication that switches off is critical, with the commits that went
// unacknowledged; acknowledged throughout is ok; installed and not enabled is not judged.
// The older plugin's names are read through their alias.
func TestStatusSemiSync(t *testing.T) {
	build := func(enabled string, f func(i int) (status string, yes, no, times int)) *vsModel {
		var b strings.Builder
		var y, n, tm int
		for i := 0; i < 30; i++ {
			st, dy, dn, dt := f(i)
			y, n, tm = y+dy, n+dn, tm+dt
			b.WriteString(vsTestSample("Uptime", fmt.Sprint(800+i), "Rpl_semi_sync_master_status", st, "Rpl_semi_sync_master_yes_tx", fmt.Sprint(y),
				"Rpl_semi_sync_master_no_tx", fmt.Sprint(n), "Rpl_semi_sync_master_no_times", fmt.Sprint(tm), "Rpl_semi_sync_master_clients", "2",
				"Rpl_semi_sync_master_tx_waits", fmt.Sprint(y), "Rpl_semi_sync_master_tx_wait_time", fmt.Sprint(y*300), "Com_insert", fmt.Sprint(y+n), "Questions", fmt.Sprint((y+n)*2)))
		}
		return vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(), "2026_12_11_10_00_00-variables": "rpl_semi_sync_master_enabled\t" + enabled + "\n"})
	}
	m := build("ON", func(i int) (string, int, int, int) {
		switch {
		case i == 12:
			return "OFF", 0, 3, 1
		case i > 12 && i < 20:
			return "OFF", 0, 5, 0
		}
		return "ON", 5, 0, 0
	})
	a := m.Advisors["semiSync"]
	if a.Level != vsCrit || !strings.Contains(a.Headline, "switched off 1 time(s)") || !strings.Contains(a.Headline, "38 commits were not acknowledged") {
		t.Errorf("fallback: %+v", a)
	}
	var titles []string
	for _, e := range m.Events {
		titles = append(titles, e.Title)
	}
	if all := strings.Join(titles, " | "); !strings.Contains(all, "Semi-synchronous replication switched off") || !strings.Contains(all, "Semi-sync on the source: OFF → ON") {
		t.Errorf("events: %s", all)
	}
	if m.status.Class("Rpl_semi_sync_master_no_tx") != "event" || len(m.status.Unknown()) != 0 {
		t.Errorf("the old names take the catalogue's classes: %v", m.status.Unknown())
	}
	m = build("ON", func(int) (string, int, int, int) { return "ON", 5, 0, 0 })
	if a := m.Advisors["semiSync"]; a.Level != vsOK || !strings.Contains(a.Headline, "waited 0.30 ms") {
		t.Errorf("acknowledged throughout: %+v", a)
	}
	m = build("ON", func(int) (string, int, int, int) { return "OFF", 0, 0, 0 })
	if a := m.Advisors["semiSync"]; a.Level != vsCrit || !strings.Contains(a.Headline, "OFF in every sample") {
		t.Errorf("enabled and never on: %+v", a)
	}
	m = build("OFF", func(int) (string, int, int, int) { return "OFF", 0, 0, 0 })
	if a, ok := m.Advisors["semiSync"]; ok {
		t.Errorf("installed and not enabled is not judged: %+v", a)
	}
}

// Group Replication's timings come out of its counters, flow control throttling is a
// warning, and logins delayed by connection_control are events.
func TestStatusGroupReplicationAndConnectionControl(t *testing.T) {
	build := func(fc string) *vsModel {
		var b strings.Builder
		for i := 0; i < 30; i++ {
			delayed := 0
			if i >= 10 {
				delayed = 4
			}
			b.WriteString(vsTestSample("Uptime", fmt.Sprint(800+i), "Gr_all_consensus_proposals_count", fmt.Sprint(i*4), "Gr_all_consensus_time_sum", fmt.Sprint(i*4*2500),
				"Gr_data_messages_sent_count", fmt.Sprint(i*10), "Gr_data_messages_sent_roundtrip_time_sum", fmt.Sprint(i*10*1200), "Gr_data_messages_sent_bytes_sum", fmt.Sprint(i*9000),
				"Gr_extended_consensus_count", "7", "group_replication_flow_control_active", fc, "Connection_control_delay_generated", fmt.Sprint(delayed), "Questions", fmt.Sprint(i*30)))
		}
		return vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(),
			"2026_12_11_10_00_00-variables": "group_replication_single_primary_mode\tON\ngroup_replication_group_name\taaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa\n"})
	}
	m := build("DISABLED")
	a := m.Advisors["groupReplication"]
	if a.Level != vsOK || !strings.Contains(a.Headline, "a consensus round took 2.50 ms") || !strings.Contains(a.Headline, "delivered to a majority in 1.20 ms") {
		t.Errorf("group replication: %+v", a)
	}
	found := false
	for _, e := range m.Events {
		found = found || strings.Contains(e.Title, "4 login(s) delayed after failed attempts")
	}
	if !found {
		t.Errorf("connection_control: %+v", m.Events)
	}
	if a := build("ACTIVE").Advisors["groupReplication"]; a.Level != vsWarn || !strings.Contains(a.Headline, "throttling in 30 sample(s)") {
		t.Errorf("flow control throttling: %+v", a)
	}
}

// A statement 8.0 lists under its old name and its new one is one marker.
func TestStatusRenamedMarkerOnce(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 6; i++ {
		n := 0
		if i >= 3 {
			n = 1
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(50+i), "Com_slave_stop", fmt.Sprint(n), "Com_replica_stop", fmt.Sprint(n), "Questions", fmt.Sprint(i)))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	if len(m.Events) != 1 || m.Events[0].Title != "STOP REPLICA" {
		t.Errorf("want one STOP REPLICA marker: %+v", m.Events)
	}
}
