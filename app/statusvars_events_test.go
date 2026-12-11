package main

import (
	"fmt"
	"strings"
	"testing"
)

// Events are read from the counters and texts in the second they moved: marker statements
// (folded when they go on), state changes, a rotation, a table flush, refusals.
func TestStatusEvents(t *testing.T) {
	type row struct {
		alter, flush, refused, maxUsed, cached, created, errlog, open float64
		state, file                                                   string
	}
	rows := []row{
		{0, 0, 0, 30, 8, 5, 3, 500, "Synced", "binlog.000007"},
		{0, 0, 0, 30, 8, 5, 3, 500, "Synced", "binlog.000007"},
		{1, 0, 0, 30, 8, 5, 3, 500, "Synced", "binlog.000007"},        // ALTER
		{3, 0, 0, 30, 8, 5, 3, 500, "Synced", "binlog.000007"},        // two more, the next second: one event
		{3, 1, 0, 30, 8, 5, 5, 40, "Donor/Desynced", "binlog.000008"}, // FLUSH, tables closed, desync, rotation, log wrote
		{3, 1, 90, 152, 0, 140, 95, 60, "Synced", "binlog.000008"},    // refusals, record, cache empty, resync
		{3, 1, 90, 152, 0, 140, 95, 60, "Synced", "binlog.000008"},
		{4, 1, 90, 152, 0, 140, 95, 60, "Synced", "binlog.000008"}, // another ALTER, later: its own event
	}
	var b strings.Builder
	for i, r := range rows {
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(700+i), "Com_alter_table", fmt.Sprint(r.alter), "Com_flush", fmt.Sprint(r.flush),
			"Connection_errors_max_connections", fmt.Sprint(r.refused), "Max_used_connections", fmt.Sprint(r.maxUsed),
			"Threads_cached", fmt.Sprint(r.cached), "Threads_created", fmt.Sprint(r.created), "Error_log_buffered_events", fmt.Sprint(r.errlog),
			"Open_tables", fmt.Sprint(r.open), "wsrep_local_state_comment", r.state, "Binlog_snapshot_file", r.file,
			"Binlog_snapshot_position", fmt.Sprint(1000+i), "wsrep_cluster_size", "3", "Questions", fmt.Sprint(i*10),
			"wsrep_evs_repl_latency", fmt.Sprintf("0.0003/0.000%d/0.0012/0.0002/9", i), "wsrep_flow_control_interval", "[ 100, 173 ]"))
	}
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{
		"2026_12_11_10_00_00-mysqladmin": b.String(),
		"2026_12_11_10_00_00-variables":  "max_connections\t151\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]vsEvent{}
	var titles []string
	for _, e := range m.Events {
		titles = append(titles, fmt.Sprintf("%d:%s", e.Sample, e.Title))
		got[e.Title] = e
	}
	want := map[string]int{
		"ALTER TABLE ×3": 3, "ALTER TABLE": 8, "FLUSH": 5, "Tables flushed: 500 open → 40": 5,
		"Galera state: Synced → Donor/Desynced": 5, "Galera state: Donor/Desynced → Synced": 6,
		"Binary log rotated: binlog.000007 → binlog.000008": 5, "90 connections refused at max_connections": 6,
		"New connection record: 152": 6, "Thread cache empty": 6, "Error log wrote 92 event(s)": 5,
	}
	for title, sample := range want {
		if e, ok := got[title]; !ok || e.Sample != sample {
			t.Errorf("want %q at sample %d; have %v", title, sample, titles)
		}
	}
	if len(m.Events) != len(want) {
		t.Errorf("%d events, want %d: %v", len(m.Events), len(want), titles)
	}
	if e := got["ALTER TABLE ×3"]; e.To != e.T+1 || e.N != 3 {
		t.Errorf("a run of ALTERs over two seconds is one event: %+v", e)
	}
	if got["90 connections refused at max_connections"].Level != vsCrit || got["Galera state: Synced → Donor/Desynced"].Level != vsWarn {
		t.Error("refusals are critical and leaving Synced is a warning")
	}
	if m.Series["errorLogEvents"] == nil {
		t.Error("the error log's events per second are a lane")
	}
	if !strings.Contains(m.Advisors["threads"].Headline, "thread cache ran empty") {
		t.Errorf("the connections finding notes the thread cache: %s", m.Advisors["threads"].Headline)
	}
	// Numbers written as text are read as numbers, not reported as changes.
	if p, ok := m.status.Parts("wsrep_evs_repl_latency", 2); !ok || len(p) != 5 || p[1] != 0.0002 || p[4] != 9 {
		t.Errorf("latency parts: %v %v", p, ok)
	}
	if p, _ := m.status.Parts("wsrep_flow_control_interval", 0); len(p) != 2 || p[1] != 173 {
		t.Errorf("flow control interval: %v", p)
	}
}

// A quiet server has no events.
func TestStatusNoEventsWhenQuiet(t *testing.T) {
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": vsTestOwnSamples([]float64{5, 5, 5, 5, 5, 5}, 3, 0)}))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Events) != 0 {
		t.Errorf("events on a quiet server: %+v", m.Events)
	}
}

// States that are wrong whenever seen are a critical verdict; performance_schema dropping
// data and a certificate about to end are said where they matter.
func TestStatusStates(t *testing.T) {
	smp := func(i int) string {
		return vsTestSample("Uptime", fmt.Sprint(50+i), "wsrep_cluster_size", "2", "wsrep_cluster_status", "non-Primary", "wsrep_ready", "OFF",
			"wsrep_connected", "ON", "Innodb_redo_log_enabled", "ON", "Performance_schema_digest_lost", "41", "Performance_schema_mutex_instances_lost", "0",
			"Ssl_server_not_after", "Dec 25 10:00:00 2026 GMT", "Innodb_buffer_pool_load_status", "Buffer pool(s) load completed at 261211 09:59:40",
			"wsrep_incoming_addresses", "10.0.0.1:3306, 10.0.0.2:3306")
	}
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": smp(0) + smp(1) + smp(2)}))
	if err != nil {
		t.Fatal(err)
	}
	s := m.Capture.States
	if s == nil || len(s.PSLost) != 1 || !strings.HasPrefix(s.PSLost[0], "Performance_schema_digest_lost 41") {
		t.Fatalf("states: %+v", s)
	}
	if len(s.Abnormal) != 2 {
		t.Errorf("abnormal: %v", s.Abnormal)
	}
	if s.CertDays != 13 || s.PoolLoadDone != "2026-12-11 09:59:40" {
		t.Errorf("certificate in %v days, pool load done %q", s.CertDays, s.PoolLoadDone)
	}
	var v *vsVerdict
	for i := range m.Verdicts {
		if m.Verdicts[i].ID == "serverState" {
			v = &m.Verdicts[i]
		}
	}
	if v == nil || v.Level != vsCrit || !strings.Contains(v.Detail, "wsrep_cluster_status is non-Primary") {
		t.Errorf("server-state verdict: %+v", v)
	}
	cert := false
	for _, c := range m.Config {
		if c.Variable == "server certificate" && c.Level == vsWarn {
			cert = true
		}
	}
	if !cert {
		t.Errorf("a certificate ending in 13 days is a configuration warning: %+v", m.Config)
	}
	if l := m.status.List("wsrep_incoming_addresses", 0); len(l) != 2 || l[1] != "10.0.0.2:3306" {
		t.Errorf("list: %v", l)
	}
}
