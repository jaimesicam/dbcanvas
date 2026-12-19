package main

import (
	"os"
	"strings"
	"sync"
	"testing"
)

// Elections, failovers, commits, routes, redirects and syncs as derived chains, on the
// packets labs of 2026-12-19 (testdata/packets-lab, cut from
// dbcanvas-notes/packets-lab-2026-12-19 to the seconds that matter, passwords masked).

var linksLabNames = map[string]map[string]string{
	"valkey": {
		"10.112.1.2": "intranet-01", "10.112.1.3": "vkc-1", "10.112.1.5": "vkc-2", "10.112.1.6": "vkc-3", "10.112.1.7": "vkc-4",
		"10.112.1.10": "vkc-5", "10.112.1.8": "vkc-6", "10.112.1.4": "vks-1", "10.112.1.11": "vks-2", "10.112.1.9": "vks-3",
	},
	"mongodb":    {},
	"postgresql": pgLabIPs,
	"mysql":      mysqlLabNames,
}

func init() {
	for n, ip := range mongoLabIPs {
		linksLabNames["mongodb"][ip] = n
	}
}

// linksLabTap is one file of a lab and the node it was taken on.
type linksLabTap struct {
	file, node, role string
}

// linksLabCapture merges a lab's files as one finished capture, each a tap on its node.
func linksLabCapture(t *testing.T, lab string, opts pktDecodeOpts, files ...linksLabTap) *pktCapture {
	t.Helper()
	names := linksLabNames[lab]
	ipOf := map[string]string{}
	hosts := map[string]pktHost{}
	for ip, n := range names {
		ipOf[n] = ip
		hosts[ip] = pktHost{IP: ip, Name: n}
	}
	if opts.PortRoles == nil && opts.ServerPort == 0 {
		r := pgLabRoles()
		for k, v := range mongoLabRoles() {
			r[k] = v
		}
		opts = pktDecodeOpts{PortRoles: r, NoDefault: true}
	}
	var taps []*pktTap
	for i, f := range files {
		buf, err := os.ReadFile("testdata/packets-lab/" + lab + "/" + f.file)
		if err != nil {
			t.Skip("lab capture not present: " + err.Error())
		}
		d, err := pktDecode(buf, opts)
		if err != nil {
			t.Fatal(err)
		}
		tap := &pktTap{ID: pktTapIDs(len(files))[i], Label: f.node, Source: "node", decoded: d, State: "ready", Role: f.role}
		if ip := ipOf[f.node]; ip != "" {
			tap.Addresses = []string{ip}
		}
		taps = append(taps, tap)
	}
	c := &pktCapture{ID: "lab", Source: "node", State: "ready", Taps: taps, mu: &sync.Mutex{}}
	c.decoded = pktMerge(taps, hosts)
	c.Hosts = pktHostsSeen(c.decoded, hosts, taps)
	return c
}

// linksModel is the capture's model, as the expectation checker builds it.
func linksModel(c *pktCapture) *pktModel {
	return pktExpectEnvOf(c).exchangesModel()
}

func derivedOf(m *pktModel, kind string) []*pktChain {
	var out []*pktChain
	for _, ch := range m.Chains {
		if ch.Derived && ch.Kind == kind {
			out = append(out, ch)
		}
	}
	return out
}

func logDerived(t *testing.T, m *pktModel) {
	t.Helper()
	for _, ch := range m.Chains {
		if ch.Derived {
			t.Logf("[%s] %s — %s %.1f ms — %s", ch.Kind, ch.Label, ch.Outcome, ch.DurMS, ch.Summary)
		}
	}
}

func checkLines(t *testing.T, c *pktCapture, lines []pktExpect, want ...string) []pktExpectResult {
	t.Helper()
	res := pktCheckExpect(c, lines)
	for i, r := range res {
		t.Logf("%-60s %-7s %s", r.Expect, r.State, r.Seen)
		if i < len(want) && r.State != want[i] {
			t.Errorf("%s: %s, want %s (%s)", r.Expect, r.State, want[i], r.Seen)
		}
	}
	return res
}

func pktBoolP(b bool) *bool { return &b }

func TestPktLinksDebugDump(t *testing.T) {
	if os.Getenv("LINKS_DEBUG") == "" {
		t.Skip()
	}
	for _, sc := range []struct {
		lab   string
		files []linksLabTap
	}{
		{"valkey", []linksLabTap{{"s4-cluster-failover-vkc-6.cap", "vkc-6", ""}, {"s4-cluster-failover-intranet.cap", "intranet-01", ""}}},
		{"valkey", []linksLabTap{{"s4-cluster-failover-intranet.cap", "intranet-01", ""}}},
		{"valkey", []linksLabTap{{"s5-sentinel-failover-vks-1.cap", "vks-1", ""}, {"s5-sentinel-failover-intranet.cap", "intranet-01", ""}}},
		{"valkey", []linksLabTap{{"s2-replication-wait-vkc-1.cap", "vkc-1", ""}}},
		{"valkey", []linksLabTap{{"s3-replica-sync-vks-1.cap", "vks-1", ""}}},
		{"valkey", []linksLabTap{{"s1-redirect-intranet.cap", "intranet-01", ""}}},
		{"mongodb", []linksLabTap{{"s4a-election-stepdown-psmdb-s1r2.cap", "psmdb-s1r2", ""}, {"s4a-election-stepdown-psm-01.cap", "psm-01", ""}}},
		{"mongodb", []linksLabTap{{"s4a-election-stepdown-psm-01.cap", "psm-01", ""}}},
		{"mongodb", []linksLabTap{{"s3-writeconcern-psm-01.cap", "psm-01", ""}, {"s3-writeconcern-psmdb-s1r1.cap", "psmdb-s1r1", ""}, {"s3-writeconcern-psmdb-s1r2.cap", "psmdb-s1r2", ""}, {"s3-writeconcern-psmdb-s1r3.cap", "psmdb-s1r3", ""}}},
		{"mongodb", []linksLabTap{{"s1-sharded-psm-01.cap", "psm-01", ""}, {"s1-sharded-psmdb-mongos.cap", "psmdb-mongos", ""}, {"s1-sharded-psmdb-s2r1.cap", "psmdb-s2r1", ""}}},
		{"postgresql", []linksLabTap{{"s5-patroni-3-failover.cap", "patroni-3", ""}, {"s5-pg-02-failover.cap", "pg-02", ""}}},
		{"postgresql", []linksLabTap{{"s4-patroni-1.cap", "patroni-1", ""}}},
	} {
		t.Logf("==== %s %v", sc.lab, sc.files)
		c := linksLabCapture(t, sc.lab, pktDecodeOpts{}, sc.files...)
		logDerived(t, linksModel(c))
	}
	d := mysqlLabDecode(t, "3-semisync-repl-1.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	t.Logf("==== mysql semisync")
	logDerived(t, mysqlLabModel(d))
	d = mysqlLabDecode(t, "2-galera-commit-pxc-1.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL, PortRoles: map[int]string{3306: pktRoleMySQL}})
	t.Logf("==== galera")
	logDerived(t, mysqlLabModel(d))
}

// recipeLines is a recipe's expectation lines, as `dbcanvas packets run` checks them.
func recipeLines(t *testing.T, name string) []pktExpect {
	t.Helper()
	rc, err := pktLoadRecipe(name)
	if err != nil {
		t.Fatal(err)
	}
	return pktExpandExpect(rc.Expect, nil)
}

func atMost(v float64) *pktExpectBound  { return &pktExpectBound{AtMost: &v} }
func atLeast(v float64) *pktExpectBound { return &pktExpectBound{AtLeast: &v} }

// Valkey cluster, automatic failover (s4b): vkc-2 stopped; vkc-6 declared it failed,
// asked for votes in epoch 11, got vkc-3's and vkc-5's, claimed the slots 108 ms later;
// the clients could not write user:2 for 7.0 s (lab: STOP → promotion 6.95 s).
func TestPktLinksValkeyClusterFailover(t *testing.T) {
	c := linksLabCapture(t, "valkey", pktDecodeOpts{},
		linksLabTap{"s4-cluster-failover-vkc-6.cap", "vkc-6", ""}, linksLabTap{"s4-cluster-failover-intranet.cap", "intranet-01", "client"})
	m := linksModel(c)
	el, fo := derivedOf(m, "election"), derivedOf(m, "failover")
	if len(el) != 1 || len(fo) != 1 {
		logDerived(t, m)
		t.Fatalf("%d elections, %d failovers, want 1 and 1", len(el), len(fo))
	}
	e := el[0].Episode
	if e.Winner != "vkc-6" || e.OldLeader != "vkc-2" || e.Term != "epoch 11" || !strings.Contains(e.Noticed, "vkc-6 declared vkc-2 failed") {
		t.Errorf("election: %+v", e)
	}
	// Who noticed first: vkc-5's gossip to vkc-6 reports vkc-2 as pfail ~0.5 s before
	// vkc-6's FAIL (lab: first pfail 6.34 s after STOP, FAIL at 6.85 s).
	if !strings.HasPrefix(e.Noticed, "vkc-5 reported vkc-2 unreachable (pfail in its gossip to vkc-6); 503 ms later") {
		t.Errorf("noticed: %s", e.Noticed)
	}
	pfail := 0
	for _, p := range c.decoded.Packets {
		if strings.Contains(p.Info, "[gossip a3e1f94ffeb5…:master,pfail]") {
			pfail++
		}
	}
	if pfail != 3 {
		t.Errorf("%d bus messages gossip vkc-2 as pfail, want 3", pfail)
	}
	granted := map[string]bool{}
	for _, v := range e.Votes {
		if v.Granted && v.Note == "" {
			granted[v.Voter] = true
		}
	}
	if !granted["vkc-3"] || !granted["vkc-5"] || len(granted) != 2 {
		t.Errorf("votes before the win: %+v", e.Votes)
	}
	if d := (e.WonAt - e.NoticedAt) * 1000; d < 600 || d > 625 {
		t.Errorf("first pfail → promotion %.1f ms, lab 611 (FAIL → promotion 108)", d)
	}
	if e.OutageMS < 6900 || e.OutageMS > 7100 || !strings.Contains(e.Clients, "answered by vkc-6") {
		t.Errorf("outage %.0f ms (%s), lab ≈ 7.0 s", e.OutageMS, e.Clients)
	}
	if !strings.Contains(el[0].Summary, "UPDATE, epoch 11") {
		t.Errorf("the UPDATE to the old primary is not in the summary: %s", el[0].Summary)
	}
	// The ACKs are linked under the REQUEST of their epoch.
	acks := 0
	for _, x := range m.Exchanges {
		if x.Link != nil && x.Link.Rule == "named: failover epoch" {
			acks++
		}
	}
	if acks < 2 {
		t.Errorf("%d ACKs linked by epoch, want ≥ 2", acks)
	}
	// Derived chains open in the Waterfall like any other.
	for _, ch := range m.Chains {
		if ch.Derived {
			if d := m.chainDetail(ch.ID, nil); d == nil || len(d.Tree) == 0 {
				t.Errorf("chain %d (%s): no detail", ch.ID, ch.Kind)
			}
		}
	}
	lines := append(recipeLines(t, "cluster-failover"),
		pktExpect{Chain: "election", Outcome: "ok"},
		pktExpect{Chain: "failover", Outcome: "ok"},
		pktExpect{Chain: "failover", DurationMs: atMost(8000)},
		pktExpect{Chain: "failover", DurationMs: atMost(5000)},
	)
	checkLines(t, c, lines, "pass", "pass", "pass", "pass", "pass", "fail")

	// The client's tap alone: the slot's MOVED names a new owner; the votes are missing.
	c = linksLabCapture(t, "valkey", pktDecodeOpts{}, linksLabTap{"s4-cluster-failover-intranet.cap", "intranet-01", ""})
	res := checkLines(t, c, []pktExpect{{Chain: "election", Outcome: "ok"}, {Text: "FAILOVER_AUTH_REQUEST"}}, "pass", "fail")
	if !strings.Contains(res[0].Seen, "16379") {
		t.Errorf("the answer should say the bus is not in the capture: %s", res[0].Seen)
	}
}

// Sentinel failover (s5): the Sentinels agree vks-1 is down, vote for vks-1's own Sentinel
// (on the failed host), which promotes vks-3; the client's get-master-addr-by-name
// changes 2 s later.
func TestPktLinksSentinelFailover(t *testing.T) {
	c := linksLabCapture(t, "valkey", pktDecodeOpts{},
		linksLabTap{"s5-sentinel-failover-vks-1.cap", "vks-1", ""}, linksLabTap{"s5-sentinel-failover-intranet.cap", "intranet-01", ""})
	m := linksModel(c)
	el := derivedOf(m, "election")
	if len(el) != 1 {
		logDerived(t, m)
		t.Fatalf("%d elections", len(el))
	}
	e := el[0].Episode
	if e.Winner != "vks-3" || e.Candidate != "vks-1's Sentinel" || e.Term != "epoch 1" || len(e.Votes) != 2 {
		t.Errorf("election: %+v", e)
	}
	if !strings.Contains(el[0].Summary, "runs on the failed primary's host") || !strings.Contains(e.Clients, "vks-3.example.net:6379") {
		t.Errorf("summary: %s", el[0].Summary)
	}
	linked := false
	for _, x := range m.Exchanges {
		if x.Link != nil && x.Link.Rule == "named: Sentinel leader" && m.name(x.Server) == "vks-3" {
			linked = true
		}
	}
	if !linked {
		t.Error("SLAVEOF NO ONE not linked under the leader's vote request")
	}
	checkLines(t, c, []pktExpect{{Chain: "election", Outcome: "ok"}, {Chain: "failover", Outcome: "ok"}, {Chain: "commit", Outcome: "ok"}},
		"pass", "pass", "unknown")
}

// MongoDB stepDown (s4a): s1r1 hands over to s1r2 with replSetStepUp; s1r1 and s1r3 vote
// in term 2; s1r2 is primary 4.9 ms after the step-up.
func TestPktLinksMongoElection(t *testing.T) {
	c := linksLabCapture(t, "mongodb", pktDecodeOpts{},
		linksLabTap{"s4a-election-stepdown-psmdb-s1r2.cap", "psmdb-s1r2", ""}, linksLabTap{"s4a-election-stepdown-psm-01.cap", "psm-01", "client"})
	m := linksModel(c)
	el := derivedOf(m, "election")
	if len(el) != 1 {
		logDerived(t, m)
		t.Fatalf("%d elections", len(el))
	}
	e := el[0].Episode
	if !e.Planned || e.Winner != "psmdb-s1r2" || e.OldLeader != "psmdb-s1r1" || e.Term != "term 2" || len(e.Votes) != 2 {
		t.Errorf("election: %+v", e)
	}
	for _, v := range e.Votes {
		if !v.Granted || v.DryRun {
			t.Errorf("vote %+v", v)
		}
	}
	steps := 0
	for _, x := range m.Exchanges {
		if x.Link != nil && x.Link.Rule == "named: replSetStepUp target" {
			steps++
		}
	}
	if steps != 2 {
		t.Errorf("%d vote requests under the step-up, want 2", steps)
	}
	checkLines(t, c, recipeLines(t, "replica-set-election"), "pass", "pass")

	// The client's tap alone: the hello replies show the new primary; no votes.
	c = linksLabCapture(t, "mongodb", pktDecodeOpts{}, linksLabTap{"s4a-election-stepdown-psm-01.cap", "psm-01", ""})
	res := checkLines(t, c, recipeLines(t, "replica-set-election"), "fail", "pass")
	if !strings.Contains(res[1].Seen, "tap the replica-set members") {
		t.Errorf("missing votes not said: %s", res[1].Seen)
	}
}

// Patroni failover (s5): patroni-1 stopped; its lease expired (revision 120), patroni-2
// won the race 2.1 s later; pg-02's probes through HAProxy failed for 28.2 s.
func TestPktLinksPatroniFailover(t *testing.T) {
	c := linksLabCapture(t, "postgresql", pktDecodeOpts{},
		linksLabTap{"s5-patroni-3-failover.cap", "patroni-3", ""}, linksLabTap{"s5-pg-02-failover.cap", "pg-02", "client"})
	m := linksModel(c)
	fo := derivedOf(m, "failover")
	if len(fo) != 2 {
		logDerived(t, m)
		t.Fatalf("%d failovers, want the expiry and the release", len(fo))
	}
	e := fo[0].Episode
	if e.Winner != "patroni-2" || e.OldLeader != "patroni-1" || e.Term != "revision 121" {
		t.Errorf("failover: %+v", e)
	}
	if d := e.WonAt - e.NoticedAt; d < 2.0 || d > 2.2 {
		t.Errorf("expiry → race %.2f s, lab 2.05", d)
	}
	if e.OutageMS < 28000 || e.OutageMS > 28500 {
		t.Errorf("client outage %.0f ms, lab 28.2 s", e.OutageMS)
	}
	if fo[1].Outcome != "open" || !strings.Contains(fo[1].Episode.Missing, "lo") {
		t.Errorf("the graceful release's winner talks to its local etcd: %+v", fo[1].Episode)
	}
	checkLines(t, c, append(recipeLines(t, "patroni-failover"),
		pktExpect{Chain: "failover", DurationMs: atLeast(28000)},
		pktExpect{Chain: "election", Outcome: "ok"}), "pass", "pass", "pass", "pass")
	// The client alone sees the outage but not who won.
	c = linksLabCapture(t, "postgresql", pktDecodeOpts{}, linksLabTap{"s5-pg-02-failover.cap", "pg-02", ""})
	res := checkLines(t, c, []pktExpect{{Chain: "failover", Outcome: "ok"}}, "unknown")
	if !strings.Contains(res[0].Seen, "2379") {
		t.Errorf("which tap is missing: %s", res[0].Seen)
	}
}

// Commits that waited for replicas, one per engine, through commit-waits-for-replicas.
func TestPktLinksCommitWaits(t *testing.T) {
	lines := recipeLines(t, "commit-waits-for-replicas")
	// Valkey: SET + WAIT 1 under four conditions; the last (healthy) one answers.
	c := linksLabCapture(t, "valkey", pktDecodeOpts{}, linksLabTap{"s2-replication-wait-vkc-1.cap", "vkc-1", "server"})
	m := linksModel(c)
	cs := derivedOf(m, "commit")
	if len(cs) != 5 {
		logDerived(t, m)
		t.Fatalf("%d commits, want W1..W5", len(cs))
	}
	for i, want := range []string{"ok", "error", "error", "ok", "ok"} {
		if cs[i].Outcome != want {
			t.Errorf("W%d: %s, want %s (%s)", i+1, cs[i].Outcome, want, cs[i].Summary)
		}
	}
	if !strings.Contains(cs[1].Summary, "WAIT 1 100 answered 0 replica(s)") {
		t.Errorf("W2: %s", cs[1].Summary)
	}
	checkLines(t, c, append(lines, pktExpect{Chain: "commit", DurationMs: atMost(5)}), "pass", "pass", "pass")
	// Only the stopped replica's commit, through an action window: fails.
	c.Action = &pktActionResult{StartedAt: cs[1].Start - 0.01, EndedAt: cs[1].End + 0.01}
	checkLines(t, c, lines[:1], "fail")

	// MySQL semi-sync: the ACK from repl-2 is the member's answer.
	d := mysqlLabDecode(t, "3-semisync-repl-1.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	c = linksCaptureOf(d, mysqlLabNames, "10.112.3.4")
	res := checkLines(t, c, lines, "pass", "pass")
	if !strings.Contains(res[0].Seen, "semi-sync ACK from repl-2") {
		t.Errorf("seen: %s", res[0].Seen)
	}
	checkLines(t, c, recipeLines(t, "replica-transaction"), "pass", "pass")

	// PostgreSQL synchronous commit: patroni-2's flush report released it.
	c = linksLabCapture(t, "postgresql", pktDecodeOpts{}, linksLabTap{"s4-patroni-1.cap", "patroni-1", "server"})
	res = checkLines(t, c, append(lines, pktExpect{Chain: "commit", DurationMs: atLeast(200)}), "pass", "pass", "pass")
	if !strings.Contains(res[0].Seen, "released by patroni-2") {
		t.Errorf("seen: %s", res[0].Seen)
	}
	checkLines(t, c, recipeLines(t, "replica-transaction"), "pass", "pass")

	// MongoDB w:majority: the secondaries' replSetUpdatePosition under the insert.
	c = linksLabCapture(t, "mongodb", pktDecodeOpts{},
		linksLabTap{"s3-writeconcern-psm-01.cap", "psm-01", "client"}, linksLabTap{"s3-writeconcern-psmdb-s1r1.cap", "psmdb-s1r1", "server"},
		linksLabTap{"s3-writeconcern-psmdb-s1r2.cap", "psmdb-s1r2", "member"}, linksLabTap{"s3-writeconcern-psmdb-s1r3.cap", "psmdb-s1r3", "member"})
	res = checkLines(t, c, lines, "pass", "pass")
	if !strings.Contains(res[1].Seen, "between server and member") {
		t.Errorf("the roles come from the taps: %s", res[1].Seen)
	}

	// Galera: the write-set leaves pxc-1 under the COMMIT.
	d = mysqlLabDecode(t, "2-galera-commit-pxc-1.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL, PortRoles: map[int]string{3306: pktRoleMySQL}})
	c = linksCaptureOf(d, mysqlLabNames, "10.112.3.9")
	checkLines(t, c, append(recipeLines(t, "galera-write-set"), pktExpect{Chain: "write-set", Outcome: "ok"}, pktExpect{Chain: "commit", RoundTrips: &pktExpectBound{Between: []string{"server", "member"}, AtLeast: atLeast(1).AtLeast}}),
		"pass", "pass", "pass", "pass")
}

// linksCaptureOf makes one decoded file a capture whose tap is the server.
func linksCaptureOf(d *pktDecoded, names map[string]string, server string) *pktCapture {
	hosts := map[string]pktHost{}
	for ip, n := range names {
		hosts[ip] = pktHost{IP: ip, Name: n}
	}
	tap := &pktTap{ID: pktTapIDs(1)[0], Label: names[server], Source: "node", decoded: d, State: "ready", Role: pktPathServer, Addresses: []string{server}}
	c := &pktCapture{ID: "lab", Source: "node", State: "ready", Taps: []*pktTap{tap}, mu: &sync.Mutex{}}
	c.decoded = pktMerge(c.Taps, hosts)
	c.Hosts = pktHostsSeen(c.decoded, hosts, c.Taps)
	return c
}

// Routed (mongos → shard), redirected (MOVED → retry) and synced (PSYNC) chains.
func TestPktLinksRoutedRedirectSync(t *testing.T) {
	c := linksLabCapture(t, "mongodb", pktDecodeOpts{},
		linksLabTap{"s1-sharded-psm-01.cap", "psm-01", "client"}, linksLabTap{"s1-sharded-psmdb-mongos.cap", "psmdb-mongos", "server"},
		linksLabTap{"s1-sharded-psmdb-s2r1.cap", "psmdb-s2r1", ""})
	m := linksModel(c)
	rs := derivedOf(m, "routed")
	found := false
	for _, r := range rs {
		if strings.Contains(r.Label, "insert lab.orders") && strings.Contains(r.Label, "psmdb-s2r1") && r.Outcome == "ok" {
			found = true
		}
	}
	if !found {
		logDerived(t, m)
		t.Error("the insert routed to psmdb-s2r1 is not a routed chain")
	}
	res := checkLines(t, c, recipeLines(t, "sharded-read-write"), "pass", "pass")
	if !strings.Contains(res[1].Seen, "shard (") {
		t.Errorf("the shard role comes from the chain: %s", res[1].Seen)
	}
	// No election there: the hello replies of several replica sets are not one set's changes.
	if n := len(derivedOf(m, "election")); n != 0 {
		t.Errorf("%d elections in a capture without one", n)
	}

	c = linksLabCapture(t, "valkey", pktDecodeOpts{}, linksLabTap{"s1-redirect-intranet.cap", "intranet-01", ""})
	m = linksModel(c)
	ok := 0
	for _, r := range derivedOf(m, "redirect") {
		if r.Outcome == "ok" && strings.Contains(r.Summary, "on a new connection") {
			ok++
		}
	}
	if ok == 0 {
		logDerived(t, m)
		t.Error("no MOVED followed by its retry on a new connection (valkey-cli -c reconnects)")
	}
	checkLines(t, c, append(recipeLines(t, "cluster-redirect"), pktExpect{Chain: "redirect", Outcome: "ok"}, pktExpect{Chain: "election", Outcome: "ok"}),
		"pass", "pass", "unknown")

	c = linksLabCapture(t, "valkey", pktDecodeOpts{}, linksLabTap{"s3-replica-sync-vks-1.cap", "vks-1", ""})
	m = linksModel(c)
	ss := derivedOf(m, "sync")
	if len(ss) != 2 || !strings.Contains(ss[0].Summary, "+CONTINUE") || !strings.Contains(ss[1].Summary, "did not know") || ss[1].DurMS < 5300 {
		logDerived(t, m)
		t.Errorf("syncs: %d", len(ss))
	}
	checkLines(t, c, append(recipeLines(t, "replica-sync"), pktExpect{Chain: "sync", Outcome: "ok"}, pktExpect{Chain: "sync", DurationMs: atLeast(5000)}),
		"pass", "pass", "pass", "pass")

	// A capture with no cluster traffic says what is missing rather than failing.
	c = pktLabCapture(t, "login")
	for _, r := range checkLines(t, c, []pktExpect{{Chain: "election", Outcome: "ok"}, {Chain: "sync", Outcome: "ok"}, {Chain: "routed", Outcome: "ok"}}, "unknown", "unknown", "unknown") {
		if !strings.Contains(r.Seen, "tap") && !strings.Contains(r.Seen, "capture") {
			t.Errorf("no hint of the missing tap: %s", r.Seen)
		}
	}
}
