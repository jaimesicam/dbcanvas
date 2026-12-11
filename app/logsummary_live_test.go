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
	"math"
	"os"
	"path/filepath"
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

// lsLint holds every corpus bundle to the invariants the page relies on.
func TestLogSummaryCorpusLint(t *testing.T) {
	ents, _ := os.ReadDir("testdata/logsummary")
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		for _, l := range lsLint(lsLoadScenario(t, e.Name())) {
			t.Errorf("%s: %s %s", e.Name(), l.Rule, l.Text)
		}
	}
	// And it does catch what it is for.
	b := &lsBundle{Finding: []lsFinding{{ID: "healthy", Sev: lsSevOK}, {ID: "x", Sev: lsSevBad, At: 20, Until: 10}}, Summary: lsSummary{FirstTS: 1, LastTS: 30}}
	got := map[string]bool{}
	for _, l := range lsLint(b) {
		got[l.Rule] = true
	}
	if !got["I1"] || !got["I12"] {
		t.Errorf("lint missed I1 or I12: %v", got)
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

type lsTruth = lsTruthFile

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
		c := lsLabCaseFrom(n, tr, b)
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

// A run that wrote the same lines matches record for record; one that wrote something else
// does not, and says which records are missing.
func TestLogSummaryRunMatchReport(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-kill")
	var inc lsIncident
	for _, in := range lsBuildIncidents(b) {
		if lsFindingIn(in, "crash") {
			inc = in
		}
	}
	plan := lsReproduce(b, inc)
	t0 := plan.Actions[0].AtTS
	// The same logs as the reproduction, with the same first action: everything is found, on time.
	m := lsMatchIncident(b, inc, plan.LabMap, t0, lsLoadScenario(t, "live-pxc-kill"), t0)
	if !m.Reproduced || m.Found != m.Total || m.Total < 5 || m.MaxDiff != 0 {
		t.Fatalf("the incident does not match itself: %s %+v", m.Summary, m.Rows)
	}
	if !strings.HasPrefix(m.Summary, "Reproduced: ") || !strings.Contains(m.Summary, "timings within 0 s") {
		t.Errorf("summary: %s", m.Summary)
	}
	// Shifted by 3 s: found, and the timing says so.
	m = lsMatchIncident(b, inc, plan.LabMap, t0, lsLoadScenario(t, "live-pxc-kill"), t0-3)
	if !m.Reproduced || m.MaxDiff < 2.9 || m.MaxDiff > 3.1 {
		t.Errorf("a 3 s shift: %s", m.Summary)
	}
	// A different incident's logs: not reproduced, with the kill's records missing.
	other := lsLoadScenario(t, "live-ps-repl")
	m = lsMatchIncident(b, inc, plan.LabMap, t0, other, other.Events[0].TS)
	if m.Reproduced || m.Found == m.Total {
		t.Errorf("replication logs reproduce a PXC kill: %s", m.Summary)
	}
	missing := false
	for _, r := range m.Rows {
		missing = missing || (!r.Found && r.Label == lsLabelEndedSilently)
	}
	if !missing {
		t.Errorf("the silent end is not reported missing: %+v", m.Rows)
	}
}

// What a run carries out for each action, and what it leaves to a person.
func TestLogSummaryRunScripts(t *testing.T) {
	for _, c := range []struct {
		do   string
		undo bool
		want string
	}{
		{"kill", false, "kill -KILL"}, {"kill", true, "systemctl start"},
		{"stop", false, `systemctl stop "$u"`}, {"restart", false, `systemctl restart "$u"`},
		{"ftwrl", false, "FLUSH TABLES"}, {"stopapplier", true, "START REPLICA"},
	} {
		a := lsAction{Do: c.do, Cmd: `mysql -e "FLUSH TABLES WITH READ LOCK"`, Undo: `mysql -e "START REPLICA SQL_THREAD"`}
		if c.do == "stopapplier" {
			a.Cmd = `mysql -e "STOP REPLICA SQL_THREAD"`
		}
		got, ok := lsRunScript(a, c.undo)
		if !ok || !strings.Contains(got, c.want) {
			t.Errorf("%s undo=%v: %q", c.do, c.undo, got)
		}
	}
	for _, do := range []string{"dupkey"} {
		if _, ok := lsRunScript(lsAction{Do: do, Cmd: "x"}, false); ok {
			t.Errorf("%s needs a person, but a run would do it", do)
		}
	}
}

// A run that reproduced is kept as a lab case, and the next incident like it finds it.
func TestLogSummaryRunBecomesALabCase(t *testing.T) {
	saved := lsLabCases()
	dir := t.TempDir()
	lsUserLabDir = dir
	defer func() {
		lsUserLabDir = ""
		lsLabMu.Lock()
		lsLab = saved
		lsLabMu.Unlock()
	}()
	b := lsLoadScenario(t, "live-pxc-kill")
	var inc lsIncident
	for _, in := range lsBuildIncidents(b) {
		if lsFindingIn(in, "crash") {
			inc = in
		}
	}
	plan := lsReproduce(b, inc)
	run := &lsRun{plan: plan}
	run.Stack, run.Title = "repro-inc-2-1210-2300", inc.Title
	ran := plan.Actions[0].AtTS
	run.Actions = []lsRunAction{{lsAction: plan.Actions[0], Ran: ran}}
	inputs := []lsInput{{Name: "pxc-1", Data: []byte("x\n")}}
	name, err := lsSaveRunCase(run, plan, inputs, b, inc.Findings)
	if err != nil || name != "run-repro-inc-2-1210-2300" {
		t.Fatalf("saved as %q: %v", name, err)
	}
	for _, f := range []string{"truth.yaml", "case.json", "pxc-1.log"} {
		if _, err := os.Stat(filepath.Join(dir, name, f)); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	y, _ := os.ReadFile(filepath.Join(dir, name, "truth.yaml"))
	if !strings.Contains(string(y), "do: kill") || !strings.Contains(string(y), "node: pxc-1") {
		t.Errorf("truth:\n%s", y)
	}
	found := false
	for _, s := range lsFindSimilar(pktEngineMySQL, inc, "live-pxc-kill") {
		found = found || (s.Case == name && len(s.Truth) > 0)
	}
	if !found {
		t.Error("the saved case is not found for the incident it reproduced")
	}
}

// The readings that are on another node's log: who won an election, why a stream ended.
func TestLogSummaryCrossNodeReadings(t *testing.T) {
	reading := func(name, label, node string) []string {
		b := lsLoadScenario(t, name)
		var out []string
		for _, e := range b.Events {
			if e.Label == label && (node == "" || lsNode(b, e.Src) == node) {
				out = append(out, e.Reading)
			}
		}
		return out
	}
	// MongoDB: the primary killed; mdb-rs-3 elected ten seconds later.
	got := strings.Join(reading("live-mongo-rs", "Election started", "mdb-rs-3"), "\n")
	if !strings.Contains(got, "This member won it") || !strings.Contains(got, "go down") {
		t.Errorf("mdb-rs-3's election: %q", got)
	}
	// mdb-rs-1 came back and took over: mdb-rs-3 stepped down for it.
	got = strings.Join(reading("live-mongo-rs", "Stepped down from PRIMARY", "mdb-rs-3"), "\n")
	if !strings.Contains(got, "mdb-rs-1 was elected at the same moment") {
		t.Errorf("mdb-rs-3's step-down: %q", got)
	}
	// Patroni: a replica's stream broke because the primary was being stopped.
	got = strings.Join(reading("p01-patroni-cluster", "The WAL stream broke", ""), "\n")
	if !strings.Contains(got, "was asked to shut down") || !strings.Contains(got, "was promoted") {
		t.Errorf("the broken stream: %q", got)
	}
	// Valkey Cluster: who replaced the failed node.
	got = strings.Join(reading("v01-cluster-failover", "A node was declared FAILED (quorum reached)", ""), "\n")
	if !strings.Contains(got, "won the election to replace it") {
		t.Errorf("the failed node: %q", got)
	}
	// And the hints reach labels that carry a name.
	if h, ok := lsHintFor("Peer rs0-2 went DOWN"); !ok || len(h.Alts) < 3 {
		t.Error("no hint for a named peer going down")
	}
}

// The reconciler: one record, one reading (C3); a consequence inside its cause (C4); a later
// fact closing an earlier one (C2).
func TestLogSummaryReconcilerRules(t *testing.T) {
	// C4: a crash and the unclean restart it caused are one thing.
	b := lsLoadScenario(t, "s08-crash-signal11")
	if lsHasFinding(b, "crash") == nil || lsHasFinding(b, "unclean-restart") != nil {
		t.Error("s08: the crash should contain the unclean restart")
	}
	// An unclean restart with no crash in the log is still reported.
	if lsHasFinding(lsLoadScenario(t, "live-ps-repl"), "unclean-restart") != nil && lsHasFinding(lsLoadScenario(t, "live-ps-repl"), "crash") == nil {
		t.Error("live-ps-repl: an unclean restart without its crash")
	}
	// C3: the probe's kill is not also a planned stop of the same member.
	b = lsLoadScenario(t, "k04-pod-kill")
	probe, clean := lsHasFinding(b, "pxcop-probe-restart"), lsHasFinding(b, "clean-stop")
	if probe == nil {
		t.Fatal("k04: no probe restart")
	}
	if clean != nil {
		for _, s := range clean.Sources {
			for _, p := range probe.Sources {
				if s == p && math.Abs(clean.At-probe.At) < 60 {
					t.Errorf("k04: %s is both killed by the probe and stopped cleanly", lsNode(b, s))
				}
			}
		}
	}
	// C2: "no backups" closed by the first backup.
	b = lsLoadScenario(t, "kg-pg-failover")
	f := lsHasFinding(b, "pgop-no-backups")
	if f == nil || f.Sev != lsSevInfo || f.Until == 0 || !strings.Contains(f.Title, "until") {
		t.Errorf("kg-pg-failover: the empty repository is not closed by the backup: %+v", f)
	}
}

// Generate beyond MySQL: a MongoDB kill bounded by the peers, PGDG's build kept, a partition.
func TestLogSummaryGenerateMoreActions(t *testing.T) {
	plan := func(name, finding string) lsRepro {
		b := lsLoadScenario(t, name)
		for _, in := range lsBuildIncidents(b) {
			if lsFindingIn(in, finding) {
				return lsReproduce(b, in)
			}
		}
		t.Fatalf("%s: no incident holds %s", name, finding)
		return lsRepro{}
	}
	// MongoDB: mdb-rs-1 killed at 10:17:26 (its peers saw it go) and started at 10:17:51.
	r := plan("live-mongo-rs", "crash")
	if len(r.Actions) != 1 || r.Actions[0].Do != "kill" || r.Actions[0].Node != "mdb-rs-1" || r.Actions[0].Hold < 24 || r.Actions[0].Hold > 26 {
		t.Errorf("mongo kill: %+v", r.Actions)
	}
	if r.UpNode != "mdb-rs:3,version=8.2" {
		t.Errorf("mongo lab: %s", r.UpNode)
	}
	// PostgreSQL from PGDG: the lab is the PGDG kind, with its member names.
	r = plan("live-pg-stream", "crash")
	if r.Kind != "pg-stream-pgdg" || len(r.Actions) != 1 || r.Actions[0].Node != "pg-stream-pgdg-2" || r.Actions[0].Do != "kill" {
		t.Errorf("pg kill: %s %+v", r.Kind, r.Actions)
	}
	// A Galera member on the minority side, with no stop or kill of its own: cut off.
	r = plan("k06-netem-partition", "quorum")
	cut := false
	for _, a := range r.Actions {
		cut = cut || a.Do == "partition"
	}
	if !cut || !strings.Contains(r.PerfSim, "start: netloss") || !strings.Contains(r.PerfSim, `loss: "100"`) {
		t.Errorf("partition: %+v\n%s", r.Actions, r.PerfSim)
	}
	if s, ok := lsRunScript(lsAction{Do: "partition"}, false); !ok || s != lsRunCut {
		t.Errorf("a run cannot cut a member off: %q", s)
	}
}

// Pasted evidence beyond the journal: SHOW REPLICA STATUS is what the replica answers now, and
// Kubernetes events say who killed a container.
func TestLogSummaryMorePasteTypes(t *testing.T) {
	obs, ok := lsReplicaStatus(`*************************** 1. row ***************************
             Replica_IO_State: Waiting for source to send event
                  Source_Host: ps-repl-1.example.net
           Replica_IO_Running: Yes
          Replica_SQL_Running: Yes
        Seconds_Behind_Source: 0
               Last_SQL_Error:
                 Channel_Name:
`, 1)
	if !ok || len(obs.Channels) != 1 || !obs.Channels[0].Running || obs.Channels[0].Source != "ps-repl-1.example.net" {
		t.Fatalf("replica status: %+v", obs)
	}
	stopped, _ := lsReplicaStatus("Slave_IO_Running: Yes\nSlave_SQL_Running: No\nLast_SQL_Error: Error 'Duplicate entry'\n", 1)
	if stopped == nil || stopped.Channels[0].Running || !strings.Contains(stopped.Channels[0].Problem, "Duplicate entry") {
		t.Errorf("a stopped applier: %+v", stopped)
	}
	// Pasted on the replica whose applier was stopped: "still stopped" becomes "started again".
	dir := filepath.Join("testdata", "logsummary", "live-ps-repl")
	var inputs []lsInput
	for _, n := range []string{"ps-repl-1.err", "ps-repl-2.err", "ps-repl-3.err"} {
		data, _ := os.ReadFile(filepath.Join(dir, n))
		in := lsInput{Name: n, Origin: "upload", Data: data}
		if n == "ps-repl-2.err" {
			in.Observed = obs
		}
		inputs = append(inputs, in)
	}
	b := lsBuild(inputs)
	f := lsHasFinding(b, "replication-stopped-ps-repl-2")
	if f == nil || !strings.Contains(f.Title, "started again") {
		t.Errorf("the pasted status does not settle the stopped applier: %+v", f)
	}
	// Kubernetes events in the bundle: the first start-up of a pod's log follows its kill.
	b = lsLoadScenario(t, "ko-ps-primary-kill")
	found := false
	for _, e := range b.Events {
		if lsIsStart(e.Label) && strings.Contains(e.Reading, "kubectl logs --previous") && strings.Contains(e.Reading, "Kubernetes stopped the container") {
			found = true
		}
	}
	if !found {
		t.Error("ko-ps-primary-kill: the restarted pod's first start-up does not name the kill")
	}
}

// Compare: the same kind of incident in two bundles, and two of a kind in one.
func TestLogSummaryCompare(t *testing.T) {
	// The ps-repl kill against itself as another capture: every record in both, as long.
	a, b := lsLoadScenario(t, "live-ps-repl"), lsLoadScenario(t, "live-ps-repl")
	c := lsCompareBundles(a, b, false)
	var kill *lsCmpPair
	for i := range c.Pairs {
		if lsFindingIn(c.Pairs[i].A, "crash") {
			kill = &c.Pairs[i]
		}
	}
	if kill == nil || kill.B == nil || kill.Score < 0.99 || kill.OnlyA+kill.OnlyB != 0 || !strings.Contains(kill.Saying, "Every record is in both") {
		t.Fatalf("a capture against itself: %+v", kill)
	}
	// Two different PXC bundles: live-pxc-kill's kill and s08's crash are the same kind of
	// thing with different records (a signal 11 writes a stack trace).
	c = lsCompareBundles(lsLoadScenario(t, "live-pxc-kill"), lsLoadScenario(t, "s08-crash-signal11"), false)
	paired := false
	for _, p := range c.Pairs {
		if lsFindingIn(p.A, "crash") && p.B != nil {
			paired = true
			if p.Both == 0 || p.Saying == "" {
				t.Errorf("kill vs crash: %+v", p)
			}
		}
	}
	if !paired {
		t.Error("the PXC kill is not paired with the PXC crash")
	}
	// A bundle with itself never pairs an incident with itself.
	c = lsCompareBundles(a, a, true)
	for _, p := range c.Pairs {
		if p.B != nil && p.B.ID == p.A.ID {
			t.Errorf("%s paired with itself", p.A.ID)
		}
	}
}

// The report carries the incidents with their lines, and the reader's notes.
func TestLogSummaryReport(t *testing.T) {
	b := lsLoadScenario(t, "live-ps-repl")
	var kill lsIncident
	for _, in := range lsBuildIncidents(b) {
		if lsFindingIn(in, "crash") {
			kill = in
		}
	}
	rec := lsBundleRec{Label: "ps-repl", Created: "2026-12-10T15:00:00Z",
		Annotations: []lsAnnotation{{Incident: kill.ID, IncFrom: kill.From, IncTitle: kill.Title, Text: "customer ran kill -9 on it", Truth: true}}}
	md := lsReport(rec, b)
	for _, want := range []string{"# Log Summary: ps-repl", "## What happened", kill.Title, "⌀ " + lsLabelEndedSilently,
		"ps-repl-3.err line", "customer ran kill -9 on it *(what was done)*", "candidate lab case", "**Settle it:**", "## Verdict"} {
		if !strings.Contains(md, want) {
			t.Errorf("the report lacks %q", want)
		}
	}
	// A note follows its incident when the bundle is read again and the ids move.
	moved := kill
	moved.ID = "inc-9"
	if len(lsNotesFor(rec.Annotations, moved)) != 1 {
		t.Error("the note is lost when the incident is renumbered")
	}
}

// Planned changes of primary are switchovers, done with DBCanvas's own switchover in a run; the
// old leader's restart during one is not a separate step.
func TestLogSummaryGenerateSwitchovers(t *testing.T) {
	first := func(name string) lsRepro {
		b := lsLoadScenario(t, name)
		for _, in := range lsBuildIncidents(b) {
			r := lsReproduce(b, in)
			for _, a := range r.Actions {
				if a.Do == "switchover" {
					return r
				}
			}
		}
		t.Fatalf("%s: no switchover read", name)
		return lsRepro{}
	}
	r := first("p01-patroni-cluster")
	if r.Actions[0].Do != "switchover" || r.Actions[0].Node != "patroni-2" || !strings.Contains(r.Actions[0].Cmd, "patronictl") {
		t.Errorf("patroni: %+v", r.Actions)
	}
	for _, a := range r.Actions {
		if a.Do == "stop" && a.Node == "patroni-1" && a.At < 15 {
			t.Errorf("the demoted leader's restart is a step of its own: %+v", a)
		}
	}
	r = first("m02-stepdown")
	if r.Actions[0].Node != "mdb-rs-2" || !strings.Contains(r.Actions[0].Cmd, "rs.stepDown") {
		t.Errorf("mongo: %+v", r.Actions)
	}
	if s, ok := lsRunScript(lsAction{Do: "switchover"}, false); !ok || s != lsRunSwitch {
		t.Error("a run cannot switch over")
	}
}

// The DBCanvas layer confirms an incident with what was done to its nodes, and only that.
func TestLogSummaryLayerConfirms(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-kill")
	var kill lsIncident
	for _, in := range lsBuildIncidents(b) {
		if lsFindingIn(in, "crash") {
			kill = in
		}
	}
	src := kill.Sources[0]
	other := -1
	for _, s := range b.Sources {
		found := false
		for _, k := range kill.Sources {
			found = found || k == s.Idx
		}
		if !found {
			other = s.Idx
		}
	}
	items := []lsLayerItem{
		{At: kill.From - 5, Src: &src, Kind: "action", Title: "Performance Sim: crash fault on pxc-1"},
		{At: kill.From - 5, Src: &src, Kind: "alert", Title: "Database down"},       // seen, not done
		{At: kill.From - 3600, Src: &src, Kind: "action", Title: "an hour earlier"}, // not this incident
	}
	if other >= 0 {
		items = append(items, lsLayerItem{At: kill.From, Src: &other, Kind: "action", Title: "another node"})
	}
	c := lsLayerConfirmations([]lsIncident{kill}, items)
	if len(c) != 1 || len(c[0].Items) != 1 || c[0].Items[0].Title != "Performance Sim: crash fault on pxc-1" {
		t.Errorf("confirmations: %+v", c)
	}
}

// The coverage matrix: every shipped case's actions are cells, and a cell whose expected
// findings all appear is "right".
func TestLogSummaryLabCoverage(t *testing.T) {
	cov := lsLabCoverage()
	if len(cov.Topologies) < 5 || len(cov.Cells) < 8 {
		t.Fatalf("matrix too small: %v × %v, %d cells", cov.Topologies, cov.Kinds, len(cov.Cells))
	}
	right := 0
	for _, c := range cov.Cells {
		if c.Status == "right" {
			right++
		}
		if c.Status == "partial" && len(c.Missing) == 0 {
			t.Errorf("%s/%s partial with nothing missing", c.Topology, c.Do)
		}
	}
	if right == 0 {
		t.Error("no cell is right")
	}
	if len(cov.Rules[lsLabelEndedSilently]) == 0 {
		t.Error("no case exercises the silent-end rule")
	}
}

// A Patroni switchover then a kill of the new leader, as it was read live. Three things the
// logs alone get wrong unless read carefully: a log that pg_rewind or pg_basebackup copied
// from another server, a rewind that found nothing to undo, and a killed leader whose lock
// outlives it.
func TestLogSummaryPatroniSwitchoverAndKill(t *testing.T) {
	b := lsLoadScenario(t, "live-patroni-switch")
	// patroni-2 was rewound from patroni-1 and patroni-3 was built from it: their files
	// begin with patroni-1's records, which are not theirs.
	for _, s := range b.Sources {
		if s.Node != "patroni-1" && s.CopiedFrom != "patroni-1" {
			t.Errorf("%s: copied from %q, want patroni-1", s.Node, s.CopiedFrom)
		}
	}
	for _, e := range b.Events {
		if lsNode(b, e.Src) == "patroni-2" && e.Label == "Promoted — new timeline" {
			t.Errorf("patroni-1's promotion at %s is read as patroni-2's", lsStamp(e.TS))
		}
	}
	// The switchover's rewind of patroni-1 found nothing to undo: only patroni-2 diverged.
	if f := lsHasFinding(b, "pg-diverged"); f == nil || strings.Contains(f.Detail, "patroni-1 was rewound") {
		t.Errorf("divergence: %+v", f)
	}
	// No primary from the kill to the promotion, about 29 s, though Patroni's lock never said so.
	if f := lsHasFinding(b, "pg-no-primary"); f == nil || f.Sev != lsSevBad || f.Until-f.At < 25 || f.Until-f.At > 35 {
		t.Errorf("no primary: %+v", f)
	}
	// The stream ending at a promotion is a timeline switch; at the kill, it says who died.
	sw, kill := false, false
	for _, e := range b.Events {
		sw = sw || strings.HasPrefix(e.Reading, "A timeline switch")
		kill = kill || (e.Label == "The WAL stream broke" && strings.Contains(e.Reading, "patroni-2's own records say it was killed"))
	}
	if !sw || !kill {
		t.Errorf("readings: timeline switch %v, killed leader %v", sw, kill)
	}
	// Creating the cluster is a note, not an incident.
	if f := lsHasFinding(b, "pg-repl-broken"); f != nil && f.Sev != lsSevInfo {
		t.Errorf("creation read as an incident: %+v", f)
	}
	// Two incidents, as it happened: a planned switchover, then the kill; Generate reads each.
	incs := lsBuildIncidents(b)
	if len(incs) != 2 || !strings.HasPrefix(incs[0].Title, "A planned switchover to patroni-2") {
		t.Fatalf("incidents: %d, first %q", len(incs), incs[0].Title)
	}
	r0, r1 := lsReproduce(b, incs[0]), lsReproduce(b, incs[1])
	if len(r0.Actions) != 1 || r0.Actions[0].Do != "switchover" || len(r1.Actions) != 1 || r1.Actions[0].Do != "kill" ||
		r1.Actions[0].Node != "patroni-2" || r1.Actions[0].Undo != "systemctl start patroni" {
		t.Errorf("generate: %+v / %+v", r0.Actions, r1.Actions)
	}
}

// A PXC member cut off by the network for 45 s, as it was read live: a partition with the
// minority side refusing queries, and Generate reading a cut of about the same length.
func TestLogSummaryPXCPartition(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-partition")
	if lsHasFinding(b, "partition") == nil || lsHasFinding(b, "quorum") == nil || lsHasFinding(b, "crash") != nil || lsHasFinding(b, "clean-stop") != nil {
		t.Fatalf("findings: %v", b.Finding)
	}
	for _, in := range lsBuildIncidents(b) {
		if !lsFindingIn(in, "quorum") {
			continue
		}
		r := lsReproduce(b, in)
		if len(r.Actions) != 1 || r.Actions[0].Do != "partition" || r.Actions[0].Node != "pxc-3" || r.Actions[0].Hold < 40 || r.Actions[0].Hold > 52 {
			t.Errorf("generate: %+v", r.Actions)
		}
		// The cut began at 16:48:37; read from the non-primary view less the suspect timeout.
		at := time.Unix(int64(r.Actions[0].AtTS), 0).UTC().Format("15:04:05")
		if at < "16:48:33" || at > "16:48:42" {
			t.Errorf("the cut is read at %s", at)
		}
		return
	}
	t.Error("no incident holds the split")
}

// A MongoDB primary frozen for 30 s, as it was read live: the frozen member's own reports of
// everybody else down, made the moment it woke, are about its pause; Generate reads a freeze.
func TestLogSummaryMongoFrozenPrimary(t *testing.T) {
	b := lsLoadScenario(t, "live-mongo-stepdown")
	fz := lsMongoFrozen(b)
	if len(fz) != 1 || fz[0].Node != "mdb-rs-2" {
		t.Fatalf("frozen: %+v", fz)
	}
	f := lsHasFinding(b, "mongo-member-down")
	if f == nil || strings.Contains(f.Detail, "mdb-rs-1 at") || strings.Contains(f.Detail, "mdb-rs-3 at") || !strings.Contains(f.Detail, "frozen or cut off") {
		t.Errorf("member down blames the others: %+v", f)
	}
	read := false
	for _, e := range b.Events {
		read = read || (e.Label == "Stepped down from PRIMARY" && lsNode(b, e.Src) == "mdb-rs-2" && strings.HasPrefix(e.Reading, "It had not been running"))
	}
	if !read {
		t.Error("the frozen primary's step-down is not read as a freeze")
	}
	for _, in := range lsBuildIncidents(b) {
		r := lsReproduce(b, in)
		for _, a := range r.Actions {
			if a.Do == "freeze" && a.Node == "mdb-rs-2" && a.Hold > 25 && a.Hold < 35 {
				return
			}
		}
	}
	t.Error("Generate does not read the freeze")
}

// A primary killed and restarted by systemd inside cluster-node-timeout, and BGSAVE backups
// on a primary, a replica, two replicas at once, and a primary and a replica at once
// (lab-vkc, 2026-12-11). The kill and the full copy it forced are one incident; the backups
// are a note with where they ran and what they cost, and never an incident.
func TestLogSummaryValkeyKillAndBackups(t *testing.T) {
	b := lsLoadScenario(t, "live-vkc-kill-bgsave")
	incs := lsBuildIncidents(b)
	if len(incs) != 1 {
		for _, in := range incs {
			t.Logf("%s %s %v", in.ID, in.Title, in.Findings)
		}
		t.Fatalf("want one incident (the kill and its full resync), got %d", len(incs))
	}
	if got := incs[0].Findings; len(got) != 2 || got[0] != "vk-killed" || got[1] != "vk-full-resync" {
		t.Errorf("the kill's incident holds %v", got)
	}
	k := lsHasFinding(b, "vk-killed")
	if k == nil || !strings.Contains(k.Detail, "no replica was promoted") {
		t.Errorf("the kill does not say that no failover followed: %+v", k)
	}
	r := lsHasFinding(b, "vk-full-resync")
	if r == nil || !strings.Contains(r.Detail, "valkey-1, had just been killed") {
		t.Errorf("the full resync is not put down to the primary's restart: %+v", r)
	}
	s := lsHasFinding(b, "vk-snapshots")
	if s == nil {
		t.Fatal("the backups are not reported")
	}
	if s.Sev != lsSevInfo {
		t.Errorf("a backup is %s, want info", s.Sev)
	}
	for _, want := range []string{"8 on demand", "12 by the save schedule"} {
		if !strings.Contains(s.Title, want) {
			t.Errorf("title %q lacks %q", s.Title, want)
		}
	}
	for _, want := range []string{"valkey-2 (primary) at 01:32:50", "valkey-5 (replica) at 01:33:52",
		"two replicas at once", "a primary and a replica of another shard at once",
		"valkey-2 and valkey-6 at 02:01:18, a primary and its own replica at once",
		"every copy of a shard was snapshotting at once", "copy-on-write peak 2 MB"} {
		if !strings.Contains(s.Detail, want) {
			t.Errorf("snapshot note lacks %q:\n%s", want, s.Detail)
		}
	}
	if u := lsHasFinding(b, "unavailable"); u != nil && strings.Contains(u.Detail, "valkey-6") {
		t.Errorf("a replica's first sync at creation was counted as time not serving: %s", u.Detail)
	}
}

// An upload whose incident a reader confirmed is promoted to a lab case from redacted files:
// the case's expectation comes from the bundle's own incident, not from the request.
func TestLogSummaryPromoteUploadToLabCase(t *testing.T) {
	saved := lsLabCases()
	dir := t.TempDir()
	lsUserLabDir = dir
	defer func() {
		lsUserLabDir = ""
		lsLabMu.Lock()
		lsLab = saved
		lsLabMu.Unlock()
	}()
	b := lsLoadScenario(t, "live-pxc-kill")
	var inc lsIncident
	for _, in := range lsBuildIncidents(b) {
		if lsFindingIn(in, "crash") {
			inc = in
		}
	}
	notes := []lsAnnotation{
		{ID: "note-1", Incident: inc.ID, IncFrom: inc.From, IncTitle: inc.Title, Text: "kill -9 on host1", Truth: true},
		{ID: "note-2", Incident: inc.ID, Text: "just a remark"},
	}
	var req lsPromoteReq
	req.Name, req.Title = "Customer PXC kill", "PXC, three members, a member killed"
	for _, s := range b.Sources {
		data, err := os.ReadFile(filepath.Join("testdata", "logsummary", "live-pxc-kill", s.Name))
		if err != nil {
			t.Fatal(err)
		}
		req.Files = append(req.Files, struct {
			Src  int    `json:"src"`
			Name string `json:"name"`
			Data string `json:"data"`
		}{s.Idx, fmt.Sprintf("host%d", s.Idx+1), string(data)})
	}
	add := func(note, do string) {
		req.Actions = append(req.Actions, struct {
			Note string `json:"note"`
			Do   string `json:"do"`
			Node string `json:"node"`
			By   string `json:"by"`
		}{note, do, "host1", "kill -9 on host1"})
	}
	// Refusals first: a note not marked as what was done, and a kind outside the vocabulary.
	add("note-2", "kill")
	if _, _, _, msg := lsPromotePlan(req, notes, b, len(b.Sources)); !strings.Contains(msg, "not") {
		t.Errorf("a plain note was accepted as the truth: %q", msg)
	}
	req.Actions = nil
	add("note-1", "the customer killed it")
	if _, _, _, msg := lsPromotePlan(req, notes, b, len(b.Sources)); !strings.Contains(msg, "kinds of action") {
		t.Errorf("free text was accepted as a kind: %q", msg)
	}
	req.Actions = nil
	add("note-1", "kill")
	name, tr, inputs, msg := lsPromotePlan(req, notes, b, len(b.Sources))
	if msg != "" || name != "upload-customer-pxc-kill" {
		t.Fatalf("plan %q: %s", name, msg)
	}
	if len(tr.Actions) != 1 || !lsHas(tr.Actions[0].Expect, "crash") {
		t.Fatalf("the case does not expect what the confirmed incident found: %+v", tr.Actions)
	}
	rb := lsBuild(inputs)
	rb.Finding = lsFindings(rb)
	c := lsLabCaseFrom(name, tr, rb)
	if err := lsWriteLabCase(name, tr, inputs, c); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"truth.yaml", "case.json", "host1.log"} {
		if _, err := os.Stat(filepath.Join(dir, name, f)); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	if len(c.Checks) != 1 || len(c.Checks[0].Missing) != 0 {
		t.Errorf("the redacted reading does not find what the original did: %+v", c.Checks)
	}
	found := false
	for _, lc := range lsLabCases() {
		found = found || lc.Case == name
	}
	if !found {
		t.Error("the promoted case is not in the library")
	}
}

// The DBCanvas layer's strip: the watcher's samples matched to the bundle's sources and kept
// to the window, and the Performance Sim runs that overlap it, read from the archive.
func TestLogSummaryLayerSamplesAndSims(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	smp := map[string][]liveSampleRow{
		"n1": {{At: 90, Role: "primary"}, {At: 100, Role: "primary", QPS: f(10)}, {At: 130, Role: "replica", Lag: f(2)}, {At: 400, Role: "replica"}},
		"n9": {{At: 100, Role: "primary"}},
	}
	got := lsLayerSamples(smp, map[string]string{"n1": "pxc-1", "n9": "proxysql"}, map[string]int{"pxc-1": 0}, 95, 300)
	if len(got) != 1 || got[0].Src != 0 || len(got[0].Points) != 2 || got[0].Points[1].Role != "replica" {
		t.Fatalf("samples: %+v", got)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "17.json"), []byte(`{"id":"17","name":"crash fault","start":100,"end":200,"points":[{"t":90,"thr":5},{"t":120,"thr":50,"p99":3.5},{"t":150,"thr":0,"errs":12}]}`), 0o644)
	os.WriteFile(filepath.Join(dir, "18.json"), []byte(`{"id":"18","name":"later","start":900,"end":1000,"points":[{"t":950,"thr":5}]}`), 0o644)
	sims := lsLayerSims(dir, "sim-1", 95, 300)
	if len(sims) != 1 || sims[0].Name != "crash fault" || len(sims[0].Points) != 2 || sims[0].Points[1].Errs != 12 {
		t.Fatalf("sims: %+v", sims)
	}
}

// xtrabackup on an InnoDB Cluster: on the primary, on a secondary, on two secondaries at once
// and on the primary and a secondary at once, then the primary killed (lab-gr, 2026-12-11).
// The backups are one note — where, in which role, how long, the lock, the size — whether
// xtrabackup's own output is here or only the line it leaves in the server's log. Creation
// is not an incident; the kill and the election it forced are one.
func TestLogSummaryGRBackupsAndKill(t *testing.T) {
	b := lsLoadScenario(t, "live-gr-backup-kill")
	for _, s := range b.Sources {
		if strings.Contains(s.Name, "xtrabackup") && (s.Engine != pktEngineXtrabackup || strings.Contains(s.Node, "xtrabackup")) {
			t.Errorf("%s read as %s, node %q", s.Name, s.Engine, s.Node)
		}
	}
	if lsHasFinding(b, "disjoint") != nil {
		t.Error("the backup logs made the bundle disjoint")
	}
	// Two incidents: the 1M-row load that outran the redo log on every member, and the kill
	// with the election it forced.
	incs := lsBuildIncidents(b)
	if len(incs) != 2 || !lsFindingIn(incs[0], "mysql-redo-pressure") || !lsFindingIn(incs[1], "crash") || !lsFindingIn(incs[1], "gr-election") {
		for _, in := range incs {
			t.Logf("%s %s %v", in.ID, in.Title, in.Findings)
		}
		t.Fatal("want two incidents: the load's redo pressure, and the kill with its election")
	}
	e := lsHasFinding(b, "gr-election")
	if e == nil || !strings.HasSuffix(e.Title, "once") {
		t.Errorf("the first primary was counted as an election: %+v", e)
	}
	f := lsHasFinding(b, "mysql-backups")
	if f == nil || f.Sev != lsSevInfo || f.Title != "6 backup(s) taken" {
		t.Fatalf("backups: %+v", f)
	}
	for _, want := range []string{"innodb-1 (primary) at 02:02:38, its start only", "innodb-2 (secondary) at 02:05:20, 3.8s, backup lock held 2.6s, 339.74 MiB, completed OK",
		"two secondaries at once", "the primary and a secondary at once", "No server logged a warning"} {
		if !strings.Contains(f.Detail, want) {
			t.Errorf("backups lack %q:\n%s", want, f.Detail)
		}
	}
	for _, in := range incs {
		if lsFindingIn(in, "mysql-backups") {
			t.Error("a backup became an incident")
		}
	}
}

func TestLogSummaryXtrabackupNodeFromName(t *testing.T) {
	for in, want := range map[string]string{"innodb-1-xtrabackup.log": "innodb-1", "pxc2_xb.log": "pxc2", "db3.backup.log": "db3",
		"xtrabackup.log": "", "backup.log": "", "node-7-xtrabackup-2.log": "node-7"} {
		if got := lsXBNodeFromName(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

// A large table changed four ways on PXC (lab-pxc, 2026-12-11): TOI ALTER and OPTIMIZE stop
// the cluster and log nothing; pt-online-schema-change shows only its copy's write volume;
// RSU is recorded member by member, with the statement. Creation is not an incident.
func TestLogSummaryPXCSchemaChanges(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-ddl")
	r := lsHasFinding(b, "galera-rsu")
	if r == nil || r.Sev != lsSevInfo {
		t.Fatalf("RSU: %+v", r)
	}
	for _, want := range []string{"`alter table lab.big engine=innodb`", "pxc-1 at 02:18:54 (desynced 3.5s), then pxc-2 at 02:19:29", "then pxc-3 at 02:20:04"} {
		if !strings.Contains(r.Detail, want) {
			t.Errorf("RSU lacks %q:\n%s", want, r.Detail)
		}
	}
	if lsHasFinding(b, "desync") != nil {
		t.Error("an RSU desync was read as a backup or wsrep_desync")
	}
	if lsHasFinding(b, "galera-toi-invisible") == nil {
		t.Error("no note that TOI is invisible")
	}
	// pt-online-schema-change's copy: the second write burst, on every member.
	p := lsHasFinding(b, "mysql-redo-pressure-2")
	if p == nil || !strings.Contains(p.Detail, "From 02:17:30 to 02:17:52 (UTC)") || !strings.Contains(p.Detail, "on pxc-1, pxc-2, pxc-3") || !strings.Contains(p.Detail, "100 MB") {
		t.Fatalf("redo pressure: %+v", p)
	}
	incs := lsBuildIncidents(b)
	if len(incs) != 2 {
		for _, in := range incs {
			t.Logf("%s %s %v", in.ID, in.Title, in.Findings)
		}
		t.Fatalf("want the two redo bursts as the only incidents, got %d", len(incs))
	}
	for _, id := range []string{"bootstrap", "sst", "disagreement"} {
		if f := lsHasFinding(b, id); f != nil && f.Sev != lsSevInfo {
			t.Errorf("%s at creation is %s", id, f.Sev)
		}
	}
}

// Bad practices on PXC and their alternatives (lab-pxc, 2026-12-11), each read as what it is.
func TestLogSummaryPXCBadPractices(t *testing.T) {
	b := lsLoadScenario(t, "live-pxc-bad-practices")
	if lsHasFinding(b, "replication-broken") != nil {
		t.Error("a statement every member failed and voted on was read as broken replication")
	}
	v := lsHasFinding(b, "galera-vote")
	if v == nil || !strings.Contains(v.Detail, "pxc-2, pxc-3 with error 3750") {
		t.Errorf("vote: %+v", v)
	}
	w := lsHasFinding(b, "galera-big-writeset")
	if w == nil || !strings.Contains(w.Detail, "At 02:37:57 pxc-1, pxc-2, pxc-3") {
		t.Errorf("big writeset: %+v", w)
	}
	c := lsHasFinding(b, "mysql-too-many-connections")
	if c == nil || !strings.HasPrefix(c.Title, "150 connection(s) refused") {
		t.Errorf("connections: %+v", c)
	}
	for _, id := range []string{"galera-rsu", "galera-toi-invisible", "galera-conflicts-invisible"} {
		if lsHasFinding(b, id) == nil {
			t.Errorf("no %s", id)
		}
	}
	// The incidents are the four write bursts (one of them the big transaction) and the
	// connection storm; creation, the RSU change and the vote are not incidents.
	var titles []string
	for _, in := range lsBuildIncidents(b) {
		titles = append(titles, in.Title)
	}
	if len(titles) != 5 || !strings.HasPrefix(titles[2], "One transaction was too large") || !strings.Contains(titles[4], "refused at max_connections") {
		t.Errorf("incidents: %q", titles)
	}
}

// PostgreSQL lock queues (lab-pg, 2026-12-11): a plain ALTER behind an open transaction makes
// the table unreadable for as long as the transaction lasts; with lock_timeout and a retry the
// waits are capped; VACUUM FULL holds the table for its run.
func TestLogSummaryPGLockQueues(t *testing.T) {
	b := lsLoadScenario(t, "live-pg-bad-practices")
	q := lsHasFinding(b, "pg-lock-queue")
	if q == nil || q.Sev != lsSevBad || !strings.Contains(q.Detail, "waited 27.1s for an exclusive lock held by process 3777") || !strings.Contains(q.Detail, "the longest 26.8s") {
		t.Errorf("queue: %+v", q)
	}
	r := lsHasFinding(b, "pg-lock-retry")
	if r == nil || r.Sev != lsSevInfo || !strings.Contains(r.Title, "retried 5 time(s)") || !strings.Contains(r.Detail, "up to 2.0s each time") {
		t.Errorf("retry: %+v", r)
	}
	w := lsHasFinding(b, "pg-lock-wait")
	if w == nil || !strings.Contains(w.Title, "1.9s") {
		t.Errorf("vacuum full: %+v", w)
	}
	var titles []string
	for _, in := range lsBuildIncidents(b) {
		titles = append(titles, in.Title)
	}
	if len(titles) != 4 {
		t.Errorf("want the queue, the VACUUM FULL wait, the connection storm and the held-back vacuum as incidents: %q", titles)
	}
	v := lsHasFinding(b, "pg-vacuum-held-back")
	if v == nil || !strings.Contains(v.Detail, "400000 dead rows left in place, by 4 runs") {
		t.Errorf("vacuum held back: %+v", v)
	}
	// Then pg_basebackup on the primary, a standby, two standbys (which left nothing) and the
	// primary with a standby: a note, never an incident.
	bk := lsHasFinding(b, "pg-backups")
	if bk == nil || bk.Sev != lsSevInfo || !strings.HasPrefix(bk.Title, "4 backup start(s)") || !strings.Contains(bk.Detail, "patroni-1 and patroni-3, the primary and a standby at once") {
		t.Errorf("backups: %+v", bk)
	}
}

// No failover manager (lab-pgs, 2026-12-11): a query killed for memory restarts the whole
// server; a standby promoted by hand while the killed primary had already been restarted by
// systemd leaves two primaries, and the third member following the old one.
func TestLogSummaryPGStreamOOMAndSplitPrimary(t *testing.T) {
	b := lsLoadScenario(t, "live-pg-stream-oom-split")
	k := lsHasFinding(b, "pg-backend-killed")
	if k == nil || !strings.Contains(k.Detail, "while running `select length(string_agg(") || !strings.Contains(k.Detail, "accepting connections again 5.5s later") {
		t.Errorf("OOM: %+v", k)
	}
	if lsHasLabel(b, "Shut down cleanly") != nil {
		t.Error("the abnormal shutdown's last line was read as a clean stop")
	}
	sp := lsHasFinding(b, "pg-split-primary")
	if sp == nil || !strings.Contains(sp.Detail, "pg-stream-1 (accepting writes since 03:47:33)") || !strings.Contains(sp.Detail, "pg-stream-3 went on replicating from the old primary") {
		t.Fatalf("split primary: %+v", sp)
	}
	incs := lsBuildIncidents(b)
	found := false
	for _, in := range incs {
		if strings.HasPrefix(in.Title, "Two primaries") {
			found = true
		}
	}
	if !found {
		t.Error("no incident is headed by the two primaries")
	}
	// The kernel's record, pasted for pg-stream-1, settles what killed the backend.
	journal := "2026-12-11T03:46:27+0000 pg-stream-1 kernel: Memory cgroup out of memory: Killed process 26987 (postgres) total-vm:1275824kB, anon-rss:900404kB, file-rss:4940kB, shmem-rss:5352kB, UID:26 pgtables:1940kB oom_score_adj:0\n" +
		"2026-12-11T03:46:27+0000 pg-stream-1 systemd[1]: postgresql-19.service: A process of this unit has been killed by the OOM killer.\n" +
		"2026-12-11T03:46:27+0000 pg-stream-1 systemd[1]: postgresql-19.service: Failed with result 'oom-kill'.\n"
	var inputs []lsInput
	for _, n := range []string{"pg-stream-1.log", "pg-stream-2.log", "pg-stream-3.log"} {
		data, _ := os.ReadFile(filepath.Join("testdata", "logsummary", "live-pg-stream-oom-split", n))
		inputs = append(inputs, lsInput{Name: n, Origin: "upload", Data: data})
	}
	inputs = append(inputs, lsInput{Name: "journal", Origin: "pasted", Engine: pktEngineHost, Node: "pg-stream-1", Data: []byte(journal)})
	hb := lsBuild(inputs)
	oom := false
	for _, e := range hb.Events {
		if hb.Sources[e.Src].Engine == pktEngineHost && e.Sev == lsSevBad && strings.Contains(strings.ToLower(e.Label), "oom") || strings.Contains(e.Label, "out of memory") {
			oom = true
		}
	}
	if !oom {
		t.Error("the pasted kernel OOM record was not read")
	}
}

// Asynchronous replication bad practices (lab-ps, 2026-12-11).
func TestLogSummaryPSBadPractices(t *testing.T) {
	b := lsLoadScenario(t, "live-ps-bad-practices")
	r := lsHasFinding(b, "replication-broken")
	if r == nil || !strings.Contains(r.Detail, "duplicate 999999999 on w.PRIMARY") || !strings.Contains(r.Detail, "errant transaction") {
		t.Errorf("writes on a replica: %+v", r)
	}
	d := lsHasFinding(b, "disk-full")
	if d == nil || !strings.Contains(d.Detail, "ps-repl-3 at 05:36:04 (writing /mnt/small/lab/fill.ibd)") {
		t.Errorf("disk full: %+v", d)
	}
	if lsHasFinding(b, "vk-persistence-failed") != nil {
		t.Error("a MySQL disk-full was read as a Valkey snapshot failure")
	}
	p := lsHasFinding(b, "mysql-redo-pressure-4")
	if p == nil || !strings.Contains(p.Detail, "It began on ps-repl-1 and reached ps-repl-3 16.9s later") {
		t.Errorf("replica applying the burst later: %+v", p)
	}
	for _, id := range []string{"mysql-lock-queue-invisible", "replica-lag", "mysql-too-many-connections"} {
		if lsHasFinding(b, id) == nil {
			t.Errorf("no %s", id)
		}
	}
}

// Valkey with no maxmemory filled until the Docker VM ran out of memory, after a long Lua
// script (lab-vk, 2026-12-11).
func TestLogSummaryValkeyOOMAndSlowScript(t *testing.T) {
	b := lsLoadScenario(t, "live-vkc-oom-lua")
	s := lsHasFinding(b, "vk-slow-script")
	if s == nil || !strings.Contains(s.Detail, "valkey-1 at 05:50:21") {
		t.Errorf("slow script: %+v", s)
	}
	h := lsHasFinding(b, "vk-host-stall")
	if h == nil || h.Sev != lsSevBad || !strings.Contains(h.Detail, "6 of the 6 nodes") || !strings.Contains(h.Detail, "OOM killer took valkey-2 at 05:53:26") {
		t.Fatalf("host stall: %+v", h)
	}
	k := lsHasFinding(b, "vk-killed")
	if k == nil || k.Title != "A server was killed by the OOM killer" {
		t.Errorf("killed: %+v", k)
	}
	incs := lsBuildIncidents(b)
	if len(incs) != 2 || !strings.HasPrefix(incs[1].Title, "Memory ran out") {
		for _, in := range incs {
			t.Logf("%s %v", in.Title, in.Findings)
		}
		t.Error("want the script and the memory exhaustion as the two incidents, the latter headed by the stall")
	}
}

// MongoDB bad practices on a three-member set (lab-mg, 2026-12-11): mongodump in the four
// combinations, an unindexed field, and three 45 s network cuts — the primary twice (writers
// at w:1 and w:majority), a secondary once, with another secondary replicating through it.
func TestLogSummaryMongoBadPractices(t *testing.T) {
	b := lsLoadScenario(t, "live-mg-bad-practices")
	var cuts []string
	for _, f := range b.Finding {
		if strings.HasPrefix(f.ID, "mongo-member-down") {
			if strings.Contains(f.Detail, "frozen") && !strings.Contains(f.Detail, "not a crash or a freeze") {
				t.Errorf("a member that kept logging was read as frozen: %s", f.Detail)
			}
			cuts = append(cuts, strings.Fields(f.Title)[0])
		}
	}
	if strings.Join(cuts, ",") != "psmrs-1,psmrs-2,psmrs-1" {
		t.Errorf("cut-off members: got %v, want psmrs-1, psmrs-2, psmrs-1", cuts)
	}
	// The isolated secondary lost sight of the primary; the set never did.
	if np := lsHasFinding(b, "mongo-no-primary"); np != nil && strings.Contains(np.Detail, "06:59") {
		t.Errorf("a secondary's isolation read as the set without a primary: %s", np.Detail)
	}
	r1, r2 := lsHasFinding(b, "mongo-rollback"), lsHasFinding(b, "mongo-rollback-2")
	if r1 == nil || r2 == nil || !strings.Contains(r2.Detail, "92 insert") || !strings.Contains(r2.Detail, "from 07:01:37.458 to 07:01:46.684") {
		t.Errorf("two rollbacks, each with its count and span: %+v / %+v", r1, r2)
	}
	c := lsHasFinding(b, "mongo-chained-stall")
	if c == nil || !strings.Contains(c.Detail, "psmrs-3 was replicating from psmrs-2") || !strings.Contains(c.Detail, "3 reached their wtimeout") {
		t.Errorf("chained replication: %+v", c)
	}
	d := lsHasFinding(b, "mongo-dumps")
	if d == nil || strings.Count(d.Detail, "at once") != 2 || !strings.Contains(d.Detail, "psmrs-1 (the primary)") || !strings.Contains(d.Detail, "psmrs-2 (the secondary) and psmrs-3 (the secondary)") {
		t.Errorf("dumps: %+v", d)
	}
	if lsHasFinding(b, "mongo-collscan-0") == nil || lsHasFinding(b, "mongo-index-build") == nil {
		t.Error("the unindexed finds and the index build")
	}
	if n := len(lsBuildIncidents(b)); n != 4 {
		t.Errorf("incidents: got %d, want 4 (the scans, then one per cut)", n)
	}
}

// PostgreSQL streaming replication with pgBackRest and PgBouncer (lab-pgx, 2026-12-11):
// backups and their failures, a standby query against vacuum, an unread slot filling pg_wal,
// and a connection storm straight and through the pool.
func TestLogSummaryPGWALBackupPool(t *testing.T) {
	b := lsLoadScenario(t, "live-pg-wal-backup-pool")
	eng := map[string]string{}
	for _, s := range b.Sources {
		eng[s.Name] = s.Engine
	}
	if eng["pgs-1.log"] != pktEnginePostgres || eng["pgs-1-pgbackrest.log"] != pktEnginePgBackRest || eng["pgbouncer-01.log"] != pktEnginePgBouncer {
		t.Errorf("sources: %v", eng)
	}
	bk := lsHasFinding(b, "pg-backups")
	if bk == nil || bk.Title != "3 backup(s)" || !strings.Contains(bk.Detail, "29 other checkpoint(s)") {
		t.Errorf("backups vs manual checkpoints: %+v", bk)
	}
	br := lsHasFinding(b, "pgbackrest-backups")
	if br == nil || !strings.Contains(br.Title, "2 failed") || !strings.Contains(br.Detail, "[050] (another was running)") || !strings.Contains(br.Detail, "[056]") {
		t.Errorf("pgBackRest runs: %+v", br)
	}
	w1, w2 := lsHasFinding(b, "pg-wal-full"), lsHasFinding(b, "pg-wal-full-2")
	if w1 == nil || w2 == nil || !strings.Contains(w1.Detail, "replication slot was invalidated") || strings.Contains(w2.Detail, "replication slot was invalidated") {
		t.Errorf("two pg_wal fillings, the slot cited by the first only: %+v / %+v", w1, w2)
	}
	if lsHasFinding(b, "disk-full") != nil {
		t.Error("pg_wal full read twice (disk-full too)")
	}
	pb := lsHasFinding(b, "pgbouncer-clients")
	if pb == nil || !strings.Contains(pb.Detail, "520 client(s) were dropped after 120 s") || !strings.Contains(pb.Detail, "200 were refused") {
		t.Errorf("PgBouncer: %+v", pb)
	}
	for _, id := range []string{"pg-slot-invalidated", "pg-recovery-conflict", "pg-vacuum-held-back", "pg-conn-limit"} {
		if lsHasFinding(b, id) == nil {
			t.Errorf("no %s", id)
		}
	}
	if lsHasFinding(b, "disjoint") != nil {
		t.Error("the pool's log was read as covering only its events")
	}
}

// Valkey AOF rewrites in four placements, a client storm, and a node at its memory limit
// killed while forking for persistence (lab-vkx, 2026-12-11).
func TestLogSummaryValkeyAOFAndForkOOM(t *testing.T) {
	b := lsLoadScenario(t, "live-vkc-aof-oom-clients")
	a := lsHasFinding(b, "vk-aof-rewrites")
	if a == nil || !strings.Contains(a.Title, "6 asked for") || !strings.Contains(a.Detail, "vkx-6 and vkx-4, two replicas at once") || strings.Contains(a.Detail, "of another shard") {
		t.Errorf("AOF rewrites: %+v", a)
	}
	k := lsHasFinding(b, "vk-killed")
	if k == nil || k.Title != "Killed by the OOM killer while forking for persistence" || !strings.Contains(k.Detail, "forked for an AOF rewrite") {
		t.Errorf("OOM during a fork: %+v", k)
	}
	if strings.Count(k.Detail, "vkx-5 forked for a snapshot at 11 Dec 08:35:03 UTC") > 1 {
		t.Error("the same fork listed twice")
	}
}

// PBM backups placed by priority, outside Kubernetes, and a connection storm (lab-mgx).
func TestLogSummaryMongoPBMAndConnLimit(t *testing.T) {
	b := lsLoadScenario(t, "live-mongo-pbm-storm")
	for _, s := range b.Sources {
		if strings.Contains(s.Node, "pbm") {
			t.Errorf("agent named after its file: %s", s.Node)
		}
	}
	bk := lsHasFinding(b, "psmdb-backup-ok")
	if bk == nil || !strings.Contains(bk.Detail, "08:24:29 UTC on mrs-1 (the primary)") || !strings.Contains(bk.Detail, "08:24:06 UTC on mrs-3 (the secondary)") {
		t.Errorf("which member took each backup: %+v", bk)
	}
	for _, id := range []string{"psmdb-pitr-who", "psmdb-pitr-nobody", "psmdb-settings"} {
		if f := lsHasFinding(b, id); f != nil {
			t.Errorf("%s outside Kubernetes, with PITR off: %s", id, f.Title)
		}
	}
	if c := lsHasFinding(b, "mongo-conn-limit"); c == nil || !strings.Contains(c.Title, "410") {
		t.Errorf("connection limit: %+v", c)
	}
}

// A shard's only member and the only config server killed in turn (lab-mgx, minimum setup).
func TestLogSummaryMongoShardedKills(t *testing.T) {
	b := lsLoadScenario(t, "live-mongo-sharded-kill")
	f := lsHasFinding(b, "mongo-shard-no-primary")
	if f == nil || !strings.Contains(f.Detail, "rs1 from 11 Dec 08:27:08 UTC") || !strings.Contains(f.Detail, "cfg from 11 Dec 08:28:21 UTC") || !strings.Contains(f.Detail, "about 15 s") {
		t.Errorf("shard and config outages: %+v", f)
	}
}

// xtrabackup in each placement on PS replication and PXC, and a storm through ProxySQL with
// and without a per-server limit below the servers' own (lab-myx, 2026-12-11).
func TestLogSummaryMySQLBackupsAndProxySQL(t *testing.T) {
	b := lsLoadScenario(t, "live-mysql-backups-proxysql")
	bk := lsHasFinding(b, "mysql-backups")
	if bk == nil || bk.Title != "10 backup(s) taken" || !strings.Contains(bk.Detail, "psr-1 and psr-3, at once") || !strings.Contains(bk.Detail, "pxb-1 and pxb-3, at once") {
		t.Errorf("backups: %+v", bk)
	}
	px := lsHasFinding(b, "proxysql-backends")
	if px == nil || !strings.Contains(px.Detail, "shunned psr-3") || !strings.Contains(px.Detail, "100 client(s) got an error") {
		t.Errorf("ProxySQL: %+v", px)
	}
	if lsHasFinding(b, "disjoint") != nil {
		t.Error("servers that logged a line per backup read as disjoint")
	}
}
