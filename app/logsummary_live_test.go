package main

// Tests built from logs read off live test stacks, 2026-12-10, whose truth was known
// because the incidents were caused on purpose.
// live-ps-repl: Percona Server 8.4, one source and two replicas.
//   - ps-repl-2's applier was stopped for 60 s at 15:24:29 (07:24:29Z) and started again;
//   - ps-repl-3 was killed with SIGKILL at 16:03:13 and started again by systemd;
//   - ps-repl-3 hit a duplicate key at 16:47 and was repaired.
// live-pxc-kill: PXC 8.4, three members.
//   - pxc-3 held a 50 s FLUSH TABLES WITH READ LOCK at 15:24;
//   - pxc-1 was killed with SIGKILL at 16:08:12.

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

func TestLogSummaryStopOnRequestIsNotABreak(t *testing.T) {
	b := lsLoadScenario(t, "live-ps-repl")
	for _, f := range b.Finding {
		if f.ID == "replication-broken" && strings.Contains(f.Detail, "ps-repl-2") {
			t.Fatalf("a replica whose applier was stopped on request was reported broken: %q", f.Detail)
		}
	}
	f := lsHasFinding(b, "replication-stopped-ps-repl-2")
	if f == nil {
		t.Fatal("the stop of ps-repl-2's applier was not reported")
	}
	if f.Sev != lsSevWarn {
		t.Errorf("a stop with no start in the log is a warning, got %s", f.Sev)
	}
	if !strings.Contains(f.Title, "would not show it starting again") {
		t.Errorf("the finding must say the log cannot show a restart: %q", f.Title)
	}
}

func TestLogSummaryRealBreakStaysBad(t *testing.T) {
	b := lsLoadScenario(t, "live-ps-repl")
	f := lsHasFinding(b, "replication-broken")
	if f == nil || f.Sev != lsSevBad {
		t.Fatalf("a duplicate-key stop is a break and stays bad, got %+v", f)
	}
	if !strings.Contains(f.Detail, "ps-repl-3") || strings.Contains(f.Detail, "ps-repl-2") {
		t.Errorf("only ps-repl-3 broke: %q", f.Detail)
	}
	if !strings.Contains(f.Advice, "START REPLICA writes nothing") {
		t.Errorf("the advice must say the log cannot show a repair: %q", f.Advice)
	}
}

func TestLogSummaryKilledReplicaIsReported(t *testing.T) {
	b := lsLoadScenario(t, "live-ps-repl")
	f := lsHasFinding(b, "crash")
	if f == nil {
		t.Fatal("ps-repl-3 was killed and the verdict says nothing")
	}
	if !strings.Contains(f.Detail, "ps-repl-3") || strings.Contains(f.Detail, "ps-repl-1") || strings.Contains(f.Detail, "ps-repl-2") {
		t.Errorf("the kill belongs to ps-repl-3 alone: %q", f.Detail)
	}
	// The lane: DOWN just before the start-up, never RUNNING across the kill.
	e := lsHasLabel(b, lsLabelEndedSilently)
	if e == nil || e.State != lsStateDown {
		t.Fatalf("no DOWN event for the unrecorded end: %+v", e)
	}
}

func TestLogSummaryKillIsOneIncidentNotTwoFindings(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-kill")
	if lsHasFinding(b, "crash") == nil {
		t.Fatal("pxc-1 was killed and there is no crash finding")
	}
	if f := lsHasFinding(b, "unclean-restart"); f != nil {
		t.Errorf("the same kill was reported a second time as an unclean restart: %q", f.Detail)
	}
}

// The wsrep-recover block has no timestamp and belongs to the start-up AFTER it. It used
// to take the previous record's time, which put it twenty minutes before the kill.
func TestLogSummaryUntimedRecoveryBlockBelongsToTheStartThatFollows(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-kill")
	var rec, start *lsEvent
	for i := range b.Events {
		e := &b.Events[i]
		if e.Src != 0 || e.TS < 1.7968e9 { // pxc-1, after 07:50Z
			continue
		}
		if e.Label == "Restarted after an unclean stop" {
			rec = e
		}
		if strings.HasPrefix(e.Label, "Server starting") && rec != nil && start == nil {
			start = e
		}
	}
	if rec == nil || start == nil {
		t.Fatalf("events missing: %v %v", rec, start)
	}
	if d := start.TS - rec.TS; d < -2 || d > 2 {
		t.Errorf("the recovery block is %.0fs from the start-up it belongs to", d)
	}
	if !rec.Approx {
		t.Error("a time borrowed from a neighbour must be marked approximate")
	}
}

// A first start on a new data directory has records before it (the initialisation) and is
// not a crash. A clean stop that is asked for, with a restart after it, is not one either.
func TestLogSummaryUnrecordedEndNeedsEvidenceOfAnEarlierRun(t *testing.T) {
	for _, name := range []string{"g01-bootstrap", "g15-innodbcluster-bootstrap", "k01-bootstrap",
		"s01-bootstrap", "r05-replica-lag", "s04-graceful-restart"} {
		b := lsLoadScenario(t, name)
		if e := lsHasLabel(b, lsLabelEndedSilently); e != nil {
			t.Errorf("%s: a normal start-up was reported as a process that ended silently", name)
		}
	}
	// A shutdown that was asked for and did not finish is a warning, not "stopped abnormally".
	b := lsLoadScenario(t, "k06-netem-partition")
	if lsHasFinding(b, "crash") != nil {
		t.Error("k06: a shutdown that was requested must not be reported as an abnormal stop")
	}
	if lsHasLabel(b, "Shutdown did not finish") == nil {
		t.Error("k06: the unfinished shutdown is not shown")
	}
	// A kill with no request is Bad.
	for _, name := range []string{"g04-crash-kill9", "s03-crash-kill9"} {
		if lsHasFinding(lsLoadScenario(t, name), "crash") == nil {
			t.Errorf("%s: a SIGKILL was not reported", name)
		}
	}
}

// TestLogSummaryCorpusGolden pins the verdict (severity, id, title) of every fixture, so a
// change to a rule shows up as a diff of the verdicts it moved. UPDATE_GOLDEN=1 rewrites.
func TestLogSummaryCorpusGolden(t *testing.T) {
	ents, err := os.ReadDir("testdata/logsummary")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var sb strings.Builder
	for _, n := range names {
		b := lsLoadScenario(t, n)
		fmt.Fprintf(&sb, "## %s\n", n)
		for _, f := range b.Finding {
			fmt.Fprintf(&sb, "%s | %s | %s\n", f.Sev, f.ID, f.Title)
		}
	}
	const golden = "testdata/logsummary_golden.txt"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("no golden file (UPDATE_GOLDEN=1 writes it): %v", err)
	}
	if string(want) != sb.String() {
		gl, wl := strings.Split(sb.String(), "\n"), strings.Split(string(want), "\n")
		for i := 0; i < len(gl) && i < len(wl); i++ {
			if gl[i] != wl[i] {
				t.Fatalf("verdicts changed (line %d)\n  now:  %s\n  was:  %s\nrun UPDATE_GOLDEN=1 go test -run CorpusGolden to accept", i+1, gl[i], wl[i])
			}
		}
		t.Fatalf("verdicts changed in length: %d lines now, %d before", len(gl), len(wl))
	}
}

func TestLogSummarySourceIsNotItsOwnBrokenReplica(t *testing.T) {
	b := lsLoadScenario(t, "r04-binlog-purged")
	f := lsHasFinding(b, "replication-broken")
	if f == nil {
		t.Fatal("the replicas that lost their logs are not reported")
	}
	if strings.Contains(f.Detail, "ps-repl-1 (") {
		t.Errorf("the source's refusal was counted as the source's own broken replication: %q", f.Detail)
	}
}

// Invariant I10: a finding's id is unique in its verdict, and every finding has what the
// page needs to show it.
func TestLogSummaryCorpusInvariants(t *testing.T) {
	ents, _ := os.ReadDir("testdata/logsummary")
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		b := lsLoadScenario(t, e.Name())
		ids := map[string]bool{}
		for _, f := range b.Finding {
			if ids[f.ID] {
				t.Errorf("%s: two findings share the id %q", e.Name(), f.ID)
			}
			ids[f.ID] = true
			if f.Title == "" || f.Sev == "" {
				t.Errorf("%s: finding %q has no title or severity", e.Name(), f.ID)
			}
		}
		// I1: "no problems" never stands beside a warning or a bad finding.
		if ids["healthy"] || ids["quiet"] {
			for _, f := range b.Finding {
				if f.Sev == lsSevBad || f.Sev == lsSevWarn {
					t.Errorf("%s: %q stands beside a %s finding %q", e.Name(), "healthy", f.Sev, f.ID)
				}
			}
		}
	}
}

// Invariant I8: a member of a replicated group is never drawn RUNNING on a deduction.
func TestLogSummaryMembersAreNeverDeducedRunning(t *testing.T) {
	ents, _ := os.ReadDir("testdata/logsummary")
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		b := lsLoadScenario(t, e.Name())
		member := map[int]bool{}
		for _, s := range b.Sources {
			if lsFlavourIsMember(s.Flavour) {
				member[s.Idx] = true
			}
		}
		for _, p := range b.Phases {
			if member[p.Src] && p.State == lsStateUp && p.Inferred {
				t.Errorf("%s: source %d is a cluster member drawn RUNNING from a deduction", e.Name(), p.Src)
				break
			}
		}
	}
}

func TestLogSummaryASourceThatIsNotALogSaysSo(t *testing.T) {
	b := lsLoadScenario(t, "r02-dupkey-conflict")
	empty := 0
	for _, s := range b.Sources {
		if s.Status == "empty" {
			empty++
		}
	}
	if empty != 2 {
		t.Errorf("two of the three files are empty, %d were reported", empty)
	}
	b = lsLoadScenario(t, "kg-pg-restore")
	found := false
	for _, f := range b.Finding {
		if strings.HasPrefix(f.ID, "source-unrecognised") {
			found = true
			if f.Sev != lsSevWarn {
				t.Errorf("a file that is not a log at all is a warning, got %s", f.Sev)
			}
		}
	}
	if !found {
		t.Error("a kubectl error saved as a log was not reported")
	}
}

// lsLoadObserved loads a fixture as if collected from nodes, with each source's observation.
func lsLoadObserved(t *testing.T, name string, obs map[string]*lsObserved) *lsBundle {
	t.Helper()
	dir := "testdata/logsummary/" + name
	ents, _ := os.ReadDir(dir)
	var in []lsInput
	for _, e := range ents {
		data, err := os.ReadFile(dir + "/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		node := strings.TrimSuffix(e.Name(), ".err")
		in = append(in, lsInput{Name: node, Origin: "node", Data: data, Observed: obs[node], ReadAt: 1796896236})
	}
	return lsBuild(in)
}

func TestLogSummaryObservationSettlesTheEndOfTheWindow(t *testing.T) {
	running := func() *lsObserved {
		return &lsObserved{At: 1796896236, Role: "replica", Access: "ro",
			Channels: []lsObservedChannel{{Source: "ps-repl-1", Running: true}}}
	}
	// As it really was: both replicas repaired and replicating.
	b := lsLoadObserved(t, "live-ps-repl", map[string]*lsObserved{
		"ps-repl-1": {At: 1796896236, Role: "primary", Access: "rw"},
		"ps-repl-2": running(), "ps-repl-3": running(),
	})
	f := lsHasFinding(b, "replication-broken")
	if f == nil || f.Sev == lsSevBad || !strings.Contains(f.Detail, "replicating again when the log was read") {
		t.Fatalf("a repaired replica must read as recovered when the server says so: %+v", f)
	}
	if s := lsHasFinding(b, "replication-stopped-ps-repl-2"); s == nil || s.Sev != lsSevInfo {
		t.Errorf("a stop followed by a silent START REPLICA is info once observed running: %+v", s)
	}
	if lsHasFinding(b, "observed") == nil {
		t.Error("the observation is not stated")
	}
	// And the other way: still stopped, confirmed.
	stopped := &lsObserved{At: 1796896236, Role: "replica",
		Channels: []lsObservedChannel{{Running: false, Problem: "Error 'Duplicate entry'"}}}
	b = lsLoadObserved(t, "live-ps-repl", map[string]*lsObserved{"ps-repl-3": stopped})
	f = lsHasFinding(b, "replication-broken")
	if f == nil || f.Sev != lsSevBad || !strings.Contains(f.Title, "the server said so") {
		t.Fatalf("a replica the server says is stopped must be a confirmed break: %+v", f)
	}
	// A server that did not answer is a finding of its own.
	b = lsLoadObserved(t, "live-ps-repl", map[string]*lsObserved{"ps-repl-1": {At: 1796896236, Down: true}})
	if lsHasFinding(b, "observed-down") == nil {
		t.Error("a server that did not answer the probe was not reported")
	}
}

// live-vk-sentinel: Valkey 9.1 with Sentinel, 2026-12-10. The primary valkey-sentinel-1 was
// frozen (SIGSTOP) 10:04:45–10:05:30; Sentinel promoted valkey-sentinel-2 and repointed -3,
// and repointed -1 when it came back.
func TestLogSummarySentinelFailoverIsNotASplitBrain(t *testing.T) {
	b := lsLoadScenario(t, "live-vk-sentinel")
	if f := lsHasFinding(b, "vk-manual-promotion"); f != nil {
		t.Errorf("a coordinated Sentinel failover was reported as a promotion by hand: %q", f.Title)
	}
	f := lsHasFinding(b, "vk-failover")
	if f == nil {
		t.Fatal("the failover is not reported")
	}
	if !strings.Contains(f.Detail, "valkey-sentinel-1, the old primary") {
		t.Errorf("the old primary's late demotion is not described: %q", f.Detail)
	}
	r := lsHasFinding(b, "vk-full-resync")
	if r == nil || r.At < 1796896000 {
		t.Fatalf("the full resync must be the old primary's at 10:05:45, not the bootstrap sync: %+v", r)
	}
	if !strings.Contains(r.Detail, "former primary") {
		t.Errorf("the resync's reason (writes past the failover point) is not given: %q", r.Detail)
	}
}

// live-pg-stream: PostgreSQL 19 streaming replication, 2026-12-10. The standby was created
// by pg_basebackup at 09:52:55 and killed with SIGKILL at 10:04:34.
func TestLogSummaryBaseBackupStartIsNotACrash(t *testing.T) {
	b := lsLoadScenario(t, "live-pg-stream")
	f := lsHasFinding(b, "crash")
	if f == nil {
		t.Fatal("the standby was killed and the verdict says nothing")
	}
	if f.At < 1796896600 { // 10:03:20Z
		t.Errorf("the crash is dated %s: the 09:52:55 start was the base backup's first start, not a crash", lsClock(f.At))
	}
	if lsHasLabel(b, "First start of a base-backup copy") == nil {
		t.Error("the base backup's first start is not recognised")
	}
}

// p01: Patroni's leader was SIGKILLed; systemd's journal line is the only record of it.
func TestLogSummarySystemdKillInAPGJournal(t *testing.T) {
	b := lsLoadScenario(t, "p01-patroni-cluster")
	if lsHasLabel(b, "systemd: the process was KILLED (SIGKILL)") == nil {
		t.Error("systemd's SIGKILL record in the Patroni journal was not read")
	}
}

// live-mongo-rs: MongoDB 8.2 replica set created at 10:16:04, primary mdb-rs-1 killed with
// SIGKILL at 10:17:26, mdb-rs-3 elected at 10:17:36, mdb-rs-1 restarted at 10:17:51.
func TestLogSummaryMongoKillIsMeasuredAndCreationIsNotAnIncident(t *testing.T) {
	b := lsLoadScenario(t, "live-mongo-rs")
	f := lsHasFinding(b, "mongo-no-primary")
	if f == nil || !strings.Contains(f.Title, "10.2s") {
		t.Fatalf("the set was without a primary from the kill to the election, 10 s: %+v", f)
	}
	for _, id := range []string{"mongo-initial-sync", "mongo-index-build"} {
		if g := lsHasFinding(b, id); g != nil && g.Sev != lsSevInfo {
			t.Errorf("%s during the set's creation is not an incident: %s %q", id, g.Sev, g.Title)
		}
	}
	if g := lsHasFinding(b, "mongo-sync-churn"); g != nil && g.Sev == lsSevBad {
		t.Errorf("sources chosen at creation and after one election are not churn: %q", g.Detail)
	}
	if lsHasFinding(b, "crash") == nil {
		t.Error("the kill of mdb-rs-1 is not reported")
	}
}
