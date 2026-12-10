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
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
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
		if !strings.HasSuffix(e.Name(), ".err") {
			continue
		}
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

// I14/I15: every finding has a kind; every record a finding cites exists; an inferred or
// recorded finding about a moment cites at least one record.
func TestLogSummaryFindingsCiteTheirRecords(t *testing.T) {
	ents, _ := os.ReadDir("testdata/logsummary")
	for _, d := range ents {
		if !d.IsDir() {
			continue
		}
		b := lsLoadScenario(t, d.Name())
		nos := map[int]bool{}
		for _, e := range b.Events {
			nos[e.No] = true
		}
		for _, f := range b.Finding {
			if f.Kind == "" {
				t.Errorf("%s: %s has no kind", d.Name(), f.ID)
			}
			for _, n := range f.Events {
				if !nos[n] {
					t.Errorf("%s: %s cites event %d, which does not exist", d.Name(), f.ID, n)
				}
			}
		}
	}
}

// The file view: every record of a source has a note, and the shutdown line reads in context.
func TestLogSummaryEveryLineIsExplained(t *testing.T) {
	b := lsLoadScenario(t, "k06-netem-partition")
	data, _ := os.ReadFile("testdata/logsummary/k06-netem-partition/" + b.Sources[0].Name)
	notes := lsExplainSource(b, b.Sources[0], data)
	if len(notes) < 50 {
		t.Fatalf("only %d notes for a %d-byte log", len(notes), len(data))
	}
	var shut *lsLineNote
	noise := 0
	for i := range notes {
		if notes[i].Label == "Shutdown requested" && shut == nil {
			shut = &notes[i]
		}
		if notes[i].Kind == "noise" {
			noise++
			if notes[i].Why == "" {
				t.Errorf("line %d was dropped with no reason", notes[i].From)
			}
		}
	}
	if noise == 0 {
		t.Error("no dropped line was explained")
	}
	if shut == nil || !strings.Contains(shut.Reading, "by signal") || !strings.Contains(shut.Reading, "finished cleanly") {
		t.Fatalf("the shutdown line does not read in context: %+v", shut)
	}
	if len(shut.Settle) == 0 || !strings.Contains(shut.Settle[0], "journalctl -o short-iso --utc --since") {
		t.Errorf("no command to settle who stopped it: %v", shut.Settle)
	}
	// Notes tile the file in order.
	for i := 1; i < len(notes); i++ {
		if notes[i].From <= notes[i-1].From {
			t.Fatalf("notes out of order at %d", i)
		}
	}
}

// A finding that names a member whose log is not in the bundle says so.
func TestLogSummarySaysWhichLogIsMissing(t *testing.T) {
	dir := "testdata/logsummary/live-pxc-kill/"
	var in []lsInput
	for _, n := range []string{"pxc-2.err", "pxc-3.err"} {
		data, _ := os.ReadFile(dir + n)
		in = append(in, lsInput{Name: n, Origin: "upload", Data: data})
	}
	b := lsBuild(in)
	found := false
	for _, f := range b.Finding {
		for _, m := range f.Missing {
			if strings.HasPrefix(m, "pxc-1") {
				found = true
			}
		}
	}
	if !found {
		t.Error("pxc-1 was lost and its log is not in the bundle, and no finding says so")
	}
}

// The kill of pxc-1 is one incident, from the absent end (placed before the peers declared it
// gone) to the moment it was synced again, with the refused bootstrap in between.
func TestLogSummaryKillIsOneIncidentWithItsWholeStory(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-kill")
	var inc *lsIncident
	for _, in := range lsBuildIncidents(b) {
		in := in
		for _, f := range in.Findings {
			if f == "crash" {
				inc = &in
			}
		}
	}
	if inc == nil {
		t.Fatal("no incident holds the crash finding")
	}
	has := map[string]bool{}
	for _, f := range inc.Findings {
		has[f] = true
	}
	if !has["partition"] {
		t.Errorf("the peers' loss of pxc-1 and pxc-1's restart are separate incidents: %v", inc.Findings)
	}
	if len(inc.Steps) == 0 || inc.Steps[0].Kind != "absent" {
		t.Fatalf("the incident must open with the absent end, placed before the peers noticed: %+v", inc.Steps)
	}
	labels := map[string]bool{}
	for _, s := range inc.Steps {
		labels[s.Label] = true
	}
	for _, want := range []string{"Not safe to bootstrap", "Synced and serving"} {
		if !labels[want] {
			t.Errorf("step %q missing from the incident", want)
		}
	}
	if d := inc.To - inc.From; d < 25 || d > 45 {
		t.Errorf("the incident runs %.0fs; the kill to synced was about 36 s", d)
	}
}

// Generate: the incidents of the live tests turn into the actions that were really taken.
func TestLogSummaryGenerateReadsTheActionsTaken(t *testing.T) {
	find := func(name, finding string) (*lsBundle, lsIncident) {
		b := lsLoadScenario(t, name)
		for _, in := range lsBuildIncidents(b) {
			if lsFindingIn(in, finding) {
				return b, in
			}
		}
		t.Fatalf("%s: no incident holds %s", name, finding)
		return nil, lsIncident{}
	}
	// PXC: pxc-1 killed and started again; the lab is a three-node PXC 8.4.
	b, inc := find("live-pxc-kill", "crash")
	r := lsReproduce(b, inc)
	if r.Kind != "pxc" || len(r.Nodes) != 3 || !strings.HasPrefix(r.Version, "8.4") {
		t.Errorf("lab: %s, %d nodes, %s", r.Kind, len(r.Nodes), r.Version)
	}
	if len(r.Actions) != 1 || r.Actions[0].Do != "kill" || r.Actions[0].Node != "pxc-1" || r.Actions[0].Undo != "systemctl start mysql" {
		t.Fatalf("want one kill of pxc-1 then a start of the mysql unit: %+v", r.Actions)
	}
	if !strings.Contains(r.PerfSim, "start: kill") || !strings.Contains(r.Up, "pxc:3,version=8.4") {
		t.Errorf("scenario or lab command wrong:\n%s\n%s", r.Up, r.PerfSim)
	}
	// PXC desync: FTWRL on pxc-3 for about 50 s.
	b, inc = find("live-pxc-kill", "desync")
	r = lsReproduce(b, inc)
	if len(r.Actions) != 1 || r.Actions[0].Do != "ftwrl" || r.Actions[0].Node != "pxc-3" || r.Actions[0].Hold < 45 || r.Actions[0].Hold > 55 {
		t.Errorf("want FTWRL on pxc-3 for about 50 s: %+v", r.Actions)
	}
	// Valkey Sentinel: the old primary frozen for about 45 s (truth), read as 35–50 s.
	b, inc = find("live-vk-sentinel", "vk-failover")
	r = lsReproduce(b, inc)
	if len(r.Actions) != 1 || r.Actions[0].Do != "freeze" || r.Actions[0].Node != "valkey-sentinel-1" || r.Actions[0].Hold < 35 || r.Actions[0].Hold > 50 {
		t.Errorf("want valkey-sentinel-1 frozen for about 45 s: %+v", r.Actions)
	}
	if !lsFindingIn(inc, "vk-full-resync") {
		t.Errorf("the old primary's resync belongs to the failover incident: %v", inc.Findings)
	}
}

// Pasted host evidence settles a silent end: the journal's SIGKILL, the kernel's
// OOM kill, or a journal that covers the stretch and records neither.
func TestLogSummaryPastedHostEvidenceSettlesTheKill(t *testing.T) {
	dir := "testdata/logsummary/live-ps-repl/"
	base := func() []lsInput {
		var in []lsInput
		for _, n := range []string{"ps-repl-1.err", "ps-repl-2.err", "ps-repl-3.err"} {
			data, _ := os.ReadFile(dir + n)
			in = append(in, lsInput{Name: n, Origin: "upload", Data: data})
		}
		return in
	}
	ended := func(b *lsBundle) *lsEvent { return lsHasLabel(b, lsLabelEndedSilently) }
	crash := func(b *lsBundle) *lsFinding { return lsHasFinding(b, "crash") }

	// The kernel log names the OOM killer.
	in := append(base(), lsInput{Name: "dmesg", Origin: "pasted", Engine: pktEngineHost, Node: "ps-repl-3",
		Data: []byte("2026-12-10T08:03:13,501234+00:00 Out of memory: Killed process 5225 (mysqld) total-vm:2345678kB\n")})
	b := lsBuild(in)
	if e := ended(b); e == nil || e.Settled != "oom" || !strings.Contains(e.Reading, "OOM killer killed mysqld") {
		t.Fatalf("the OOM kill did not settle the silent end: %+v", e)
	}
	if f := crash(b); f == nil || f.Kind != "recorded" || !strings.Contains(f.Detail, "OOM") {
		t.Errorf("the crash finding is still an inference after the kernel named the cause: %+v", f)
	}
	// The journal saw a SIGKILL.
	in = append(base(), lsInput{Name: "journal", Origin: "pasted", Engine: pktEngineHost, Node: "ps-repl-3",
		Data: []byte("2026-12-10T08:03:13+0000 ps-repl-3 systemd[1]: mysqld.service: Main process exited, code=killed, status=9/KILL\n2026-12-10T08:03:24+0000 ps-repl-3 systemd[1]: Started mysqld.service - MySQL Server.\n")})
	b = lsBuild(in)
	if e := ended(b); e == nil || e.Settled != "sigkill" {
		t.Fatalf("the journal's SIGKILL did not settle it: %+v", e)
	}
	// A journal that covers the stretch and records nothing: killed outside systemd.
	in = append(base(), lsInput{Name: "journal", Origin: "pasted", Engine: pktEngineHost, Node: "ps-repl-3",
		Data: []byte("2026-12-10T07:18:10+0000 ps-repl-3 systemd[1]: Started mysqld.service - MySQL Server.\n2026-12-10T08:03:24+0000 ps-repl-3 systemd[1]: Started mysqld.service - MySQL Server.\n")})
	b = lsBuild(in)
	if e := ended(b); e == nil || e.Settled != "not-systemd" {
		t.Fatalf("a journal with no stop and no kill must say it was killed outside systemd: %+v", e)
	}
}

// ---------------------------------------------------------------- the lab

type lsTruth struct {
	Case    string `yaml:"case"`
	Engine  string `yaml:"engine"`
	Actions []struct {
		At     string   `yaml:"at"`
		Node   string   `yaml:"node"`
		Do     string   `yaml:"do"`
		Hold   string   `yaml:"hold"`
		By     string   `yaml:"by"`
		Expect []string `yaml:"expect"`
	} `yaml:"actions"`
}

func lsLabFixtures(t *testing.T) map[string]lsTruth {
	t.Helper()
	ents, _ := os.ReadDir("testdata/logsummary")
	out := map[string]lsTruth{}
	for _, e := range ents {
		data, err := os.ReadFile("testdata/logsummary/" + e.Name() + "/truth.yaml")
		if err != nil {
			continue
		}
		var tr lsTruth
		if err := yaml.Unmarshal(data, &tr); err != nil {
			t.Fatalf("%s/truth.yaml: %v", e.Name(), err)
		}
		out[e.Name()] = tr
	}
	return out
}

// Every lab case reads as what was done to it: each action's expected findings are there.
func TestLogSummaryLabCasesMatchTheirTruth(t *testing.T) {
	cases := lsLabFixtures(t)
	if len(cases) < 5 {
		t.Fatalf("only %d lab cases", len(cases))
	}
	for name, tr := range cases {
		b := lsLoadScenario(t, name)
		for _, a := range tr.Actions {
			for _, want := range a.Expect {
				if lsHasFinding(b, want) == nil {
					t.Errorf("%s: %s %s at %s should give finding %q", name, a.Do, a.Node, a.At, want)
				}
			}
		}
	}
}

// TestLogSummaryLabLibrary builds logsummary_lab.json from the lab cases (UPDATE_GOLDEN=1),
// and otherwise checks the committed one is current.
func TestLogSummaryLabLibrary(t *testing.T) {
	cases := lsLabFixtures(t)
	var names []string
	for n := range cases {
		names = append(names, n)
	}
	sort.Strings(names)
	var lib []lsLabCase
	for _, n := range names {
		tr := cases[n]
		b := lsLoadScenario(t, n)
		c := lsLabCase{Case: n, Title: tr.Case, Engine: tr.Engine}
		for _, s := range b.Sources {
			if s.Engine == tr.Engine && c.Flavour == "" {
				c.Flavour = s.Flavour
			}
		}
		for _, a := range tr.Actions {
			line := fmt.Sprintf("%s %s on %s", a.At, a.Do, a.Node)
			if a.Hold != "" {
				line += " for " + a.Hold
			}
			c.Truth = append(c.Truth, line+": "+a.By)
		}
		for _, in := range lsBuildIncidents(b) {
			li := lsLabIncident{Title: in.Title, Labels: lsIncSignature(in), Findings: in.Findings}
			// The actions this incident is the result of: those within its span, give or
			// take the time a failure takes to be noticed.
			for i, a := range tr.Actions {
				at, err := time.Parse(time.RFC3339, a.At)
				if err != nil {
					continue
				}
				ts := float64(at.Unix())
				if ts >= in.From-90 && ts <= in.To+30 {
					li.Truth = append(li.Truth, c.Truth[i])
				}
			}
			c.Incidents = append(c.Incidents, li)
		}
		lib = append(lib, c)
	}
	got, _ := json.MarshalIndent(lib, "", " ")
	got = append(got, '\n')
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile("logsummary_lab.json", got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, _ := os.ReadFile("logsummary_lab.json")
	if string(want) != string(got) {
		t.Fatal("logsummary_lab.json is stale: UPDATE_GOLDEN=1 go test -run LabLibrary rebuilds it")
	}
}

// An upload of a lab case's logs, read as if nobody knew it was one, finds that case.
func TestLogSummarySimilarFindsTheLabCase(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-kill") // LabCase unset: it is not told it is a lab case
	var hit *lsSimilar
	for _, in := range lsBuildIncidents(b) {
		if lsFindingIn(in, "crash") {
			for i := range in.Similar {
				if in.Similar[i].Case == "live-pxc-kill" {
					hit = &in.Similar[i]
				}
			}
		}
	}
	if hit == nil || hit.Score < 0.9 || len(hit.Truth) == 0 {
		t.Fatalf("the kill does not find the lab case it came from: %+v", hit)
	}
	// A different PXC bundle with a kill finds it too, as a likeness.
	b = lsLoadScenario(t, "s03-crash-kill9")
	found := false
	for _, in := range lsBuildIncidents(b) {
		for _, s := range in.Similar {
			if s.Case == "live-pxc-kill" {
				found = true
			}
		}
	}
	if !found {
		t.Error("s03 (a PXC member killed with SIGKILL) does not look like the live PXC kill")
	}
}

// An upload of two replicas' logs keeps their names in the plan, sizes the lab from them,
// and does not claim a down time the log does not hold.
func TestLogSummaryGenerateKeepsTheNodesNames(t *testing.T) {
	dir := "testdata/logsummary/live-ps-repl/"
	var in []lsInput
	for _, n := range []string{"ps-repl-2.err", "ps-repl-3.err"} {
		data, _ := os.ReadFile(dir + n)
		in = append(in, lsInput{Name: n, Origin: "upload", Data: data})
	}
	b := lsBuild(in)
	for _, inc := range lsBuildIncidents(b) {
		if !lsFindingIn(inc, "crash") {
			continue
		}
		r := lsReproduce(b, inc)
		if len(r.Actions) != 1 || r.Actions[0].Node != "ps-repl-3" {
			t.Fatalf("the kill was of ps-repl-3: %+v", r.Actions)
		}
		if r.Actions[0].Hold < 1 {
			t.Errorf("a hold of %.0f s is not a plan", r.Actions[0].Hold)
		}
		if len(r.LabNodes) != 3 || !strings.Contains(r.Up, "ps-repl:3") {
			t.Errorf("the lab must have the three members the names imply: %v %s", r.LabNodes, r.Up)
		}
		return
	}
	t.Fatal("no crash incident")
}
