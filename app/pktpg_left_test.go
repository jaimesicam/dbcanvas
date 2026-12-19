package main

import (
	"strings"
	"testing"
)

// s5: patroni-3's walreceiver reconnects to the new leader patroni-2 (a trimmed slice of
// s5-patroni-3.cap: the WAL bodies zeroed, the SCRAM proof masked, the WAL bursts cut):
// START_REPLICATION on timeline 1, which patroni-2 ends (next_tli) because it was
// promoted, then TIMELINE_HISTORY 2 and START_REPLICATION on timeline 2.
func TestPktPGLabWalsenderStart(t *testing.T) {
	d := pgLabDecode(t, "s5-patroni-3-walsender.cap")
	if len(pgLabInfos(d, `START_REPLICATION SLOT "patroni_3" 0/04000000 TIMELINE`)) != 2 {
		t.Fatal("the two START_REPLICATION commands not decoded")
	}
	m := pgLabModel(d)
	var syncs []*pktChain
	for _, c := range m.Chains {
		if c.Kind == "sync" {
			syncs = append(syncs, c)
		}
	}
	if len(syncs) != 2 {
		t.Fatalf("%d sync chains, want 2 (timeline 1, timeline 2)", len(syncs))
	}
	for i, c := range syncs {
		if c.Label != "Replica patroni-3 syncs from patroni-2 (PostgreSQL)" || c.Outcome != "ok" || c.Episode == nil {
			t.Fatalf("sync chain %q %s", c.Label, c.Outcome)
		}
		want := []string{"WAL streams (CopyBoth) from 0/04000000 on timeline 1, slot patroni_3", "WAL streams (CopyBoth) from 0/04000000 on timeline 2, slot patroni_3"}[i]
		if !strings.HasPrefix(c.Episode.Detail, want) {
			t.Errorf("sync %d detail %q, want %q", i, c.Episode.Detail, want)
		}
	}
	if !strings.Contains(syncs[0].Episode.Detail, "patroni-2 ended timeline 1") || syncs[0].DurMS < 100 {
		t.Errorf("timeline 1's end not in its chain: %q, %.1f ms", syncs[0].Episode.Detail, syncs[0].DurMS)
	}
	if strings.Contains(syncs[1].Episode.Detail, "ended timeline") {
		t.Errorf("timeline 2 reported ended: %q", syncs[1].Episode.Detail)
	}
}

// s5 after the failover, on the new primary patroni-2's tap only: Patroni's /sync key names
// patroni-3 the synchronous standby; patroni-1 (rejoined, asynchronous) confirms the same
// WAL first. Every probe commit is released by patroni-3's report, never credited to
// patroni-1. (A trimmed slice of s5-patroni-2.cap: the etcd put, then three seconds of
// probes; WAL bodies zeroed, SCRAM proofs masked.)
func TestPktPGLabSyncStandbyNamed(t *testing.T) {
	d := pgLabDecode(t, "s5-patroni-2-sync.cap")
	pgLabNoMisframe(t, d)
	m := pgLabModel(d)
	commits, async := 0, 0
	for _, x := range m.Exchanges {
		if !strings.Contains(x.Label, "values('s5-") {
			continue
		}
		t.Logf("%s: %s", pktShort(x.Label), x.Note)
		if !strings.HasPrefix(x.Note, "Synchronous commit") {
			continue
		}
		commits++
		if !strings.Contains(x.Note, "released by patroni-3's report") || !strings.Contains(x.Note, "named by Patroni's /sync key in etcd (sync_standby patroni-3)") {
			t.Errorf("%q: %s", x.Label, x.Note)
		}
		if strings.Contains(x.Note, "patroni-1 (asynchronous) confirmed") {
			async++
		}
		for _, c := range x.Children {
			if l := m.Exchanges[c].Link; l != nil && l.Rule == "named: LSN" && strings.Contains(l.Why, "patroni-1 reported") {
				t.Errorf("%q credited to the asynchronous patroni-1: %s", x.Label, l.Why)
			}
		}
	}
	if commits < 4 {
		t.Errorf("%d probe commits read as synchronous, want at least 4", commits)
	}
	if async == 0 {
		t.Error("no commit notes the asynchronous standby that confirmed first")
	}
}

// s4 on the leader's tap only, nothing naming the synchronous standby: the rule finds
// patroni-2 from the reports that released the commits; synchronous_commit=local commits
// are not credited to anyone, and patroni-3 (async, its reports faster under netem) never.
func TestPktPGLabSyncStandbyByReports(t *testing.T) {
	m := pgLabModel(pgLabDecode(t, "s4-patroni-1.cap"))
	want := map[string]bool{"s4-sync": true, "s4-apply": true, "s4-d-sync": true, "s4-d-sync2": true, "s4-async": false, "s4-d-async": false}
	seen := 0
	for _, x := range m.Exchanges {
		for app, sync := range want {
			if !strings.Contains(x.Label, "values('"+app+"')") {
				continue
			}
			seen++
			t.Logf("%s: %s", app, x.Note)
			released := strings.HasPrefix(x.Note, "Synchronous commit")
			if released != sync || (sync && !strings.Contains(x.Note, "released by patroni-2's report")) {
				t.Errorf("%s (sync %v): %q", app, sync, x.Note)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d of the %d s4 commits found", seen, len(want))
	}
}

// s3: PgBouncer's server leg in TLS (as deployed). Every back exchange — the server
// connections' connect and handshake, the auth_query, the SET and the statement — goes
// under the client request PgBouncer was answering, by order, and is weak: never strong.
func TestPktPGLabPgBouncerTLSBack(t *testing.T) {
	m := pgLabModel(pgLabDecode(t, "s3-pgbouncer-01.cap"))
	n := 0
	for _, x := range m.Exchanges {
		if m.host(x.Client) != "10.112.2.9" || pktPortOf(x.Server) != 5432 || x.Kind == "connection" {
			continue
		}
		if x.Link == nil || x.Link.Rule != "TLS back leg: linked by order" || x.Link.Strength != "weak" {
			t.Errorf("back exchange %q linked by %+v", x.Label, x.Link)
			continue
		}
		n++
		p := m.Exchanges[x.Parent]
		if m.host(p.Server) != "10.112.2.9" || pktPortOf(p.Server) != 6432 {
			t.Errorf("back exchange %q under %q", x.Label, p.Label)
		}
	}
	if n < 20 {
		t.Errorf("%d back exchanges linked by order, want every one (24)", n)
	}
	routed := 0
	for _, c := range m.Chains {
		if c.Kind == "routed" && strings.Contains(c.Summary, "TLS back leg") {
			routed++
		}
	}
	if routed < 4 {
		t.Errorf("%d routed chains through the TLS back leg, want one per client statement", routed)
	}
}
