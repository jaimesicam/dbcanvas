package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Gates: when a rule may speak at all.
//
// Every advisor computes its finding from the series as before. Before the page shows a
// warning, the rule's gates are checked against the capture's anatomy (stalksummary_anatomy.go):
// enough samples, enough activity for a ratio to mean anything, the role the rule is about,
// a server past its warm-up, and a condition that held for long enough to be more than one
// second's noise. A rule that fails a gate is not shown as a finding; it is listed under
// "Why not?" with the gate and the number that failed it, so a reader can see what was
// considered and set aside rather than wondering whether it was checked.

// vsHeld is one rule that had something to say and was held back by a gate.
type vsHeld struct {
	ID       string `json:"id"`
	Gate     string `json:"gate"`   // coverage | activity | role | warm-up | window | persistence | own-load
	Reason   string `json:"reason"` // the number that failed it
	Would    string `json:"would"`  // the level it would have had
	Headline string `json:"headline,omitempty"`
}

// vsGate checks one advisor's finding; it returns the gate and reason when the finding must
// be held, or "" to let it stand.
type vsGate func(m *vsModel, v *vsVerdict) (gate, reason string)

// vsMinSamples is the coverage gate: fewer one-second samples than this and a median is a
// guess. 20 is the usual count for one iteration; DBCanvas's own captures are 30 s iterations.
const vsMinSamples = 20

// vsActivityReadReqs: a buffer-pool miss ratio over fewer read requests than this is noise
// (a ratio of 12 reads is not reported).
const vsActivityReadReqs = 1000

var vsWarmupRules = map[string]bool{
	"bufferPoolReads": true, "bufferPoolPages": true, "innodbIO": true, "tableCache": true,
	"handlerReadRndNext": true, "bufferPoolPressure": true,
}

var vsAdvisorGates = map[string][]vsGate{
	"cpu":             {gateSharedHost},
	"bufferPoolReads": {gateCoverage("bufferPool"), gateWarmup, gateReadActivity},
	"bufferPoolPages": {gateCoverage("bufferPool"), gateWarmup},
	"innodbIO":        {gateCoverage("innodbIO"), gateWarmup},
	"tableCache":      {gateCoverage("tableCache"), gateWarmup},
	"tmpDiskTables":   {gateCoverage("tmpDiskTables")},
	"rowLockWaits":    {gateCoverage("rowLockWaits"), gatePersist("rowLockWaits", "perSec", 1)},
	"handlerReadRndNext": {gateCoverage("handlerReadRndNext"), gateWarmup,
		gatePersist("handlerReadRndNext", "net", scanRowsPerSecWarn)},
	"slowQueries":    {gateCoverage("slowQueries"), gateLongQueryTime},
	"abortedConns":   {gateCoverage("abortedConns")},
	"replicationLag": {gateRole("replica")},
	"galera":         {gateRole("galera")},
	// Waits for a free page are normal while a pool fills after a start.
	"bufferPoolPressure": {gateCoverage("bpPressure"), gateWarmup},
	"purgeLag":           {gateCoverage("purgeLag")},
	"applyScan":          {gateRole("replica")},
	"galeraConflicts":    {gateRole("galera")},
	"groupReplication":   {gateRole("group-replication")},
}

// vsVerdictGates are the same gates for the top-level verdicts, which read the same series.
var vsVerdictGates = map[string][]vsGate{
	"bufferPool": {gateCoverage("bufferPool"), gateWarmup, gateReadActivity},
	"pageCache":  {gateCoverage("bufferPool"), gateWarmup, gateReadActivity},
	"saturation": {gateSharedHost},
}

// applyGates runs after computeAdvisors: a warning or worse that fails a gate is moved to
// m.Held and the chart's advisor is set to info with the reason, so the chart still
// explains itself.
func applyGates(m *vsModel) {
	keys := make([]string, 0, len(m.Advisors))
	for k := range m.Advisors {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := m.Advisors[k]
		if v.Level != vsWarn && v.Level != vsCrit {
			continue
		}
		for _, g := range vsAdvisorGates[k] {
			gate, reason := g(m, &v)
			if gate == "" {
				continue
			}
			m.Held = append(m.Held, vsHeld{ID: k, Gate: gate, Reason: reason, Would: v.Level, Headline: v.Headline})
			v.Level = vsInfo
			v.Action = "Held back (" + gate + "): " + reason + ". " + v.Action
			v.Detail = v.Means + " " + v.Action
			m.Advisors[k] = v
			break
		}
	}
	for i := range m.Verdicts {
		v := &m.Verdicts[i]
		if v.Level != vsWarn && v.Level != vsCrit {
			continue
		}
		for _, g := range vsVerdictGates[v.ID] {
			gate, reason := g(m, v)
			if gate == "" {
				continue
			}
			m.Held = append(m.Held, vsHeld{ID: "verdict:" + v.ID, Gate: gate, Reason: reason, Would: v.Level, Headline: v.Headline})
			v.Level = vsInfo
			v.Detail = "Held back (" + gate + "): " + reason + ". " + v.Detail
			break
		}
	}
}

func gateCoverage(series string) vsGate {
	return func(m *vsModel, v *vsVerdict) (string, string) {
		s := m.Series[series]
		if s == nil {
			return "", ""
		}
		if n := len(s.Points); n < vsMinSamples {
			return "coverage", fmt.Sprintf("%d samples, fewer than the %d a median needs", n, vsMinSamples)
		}
		return "", ""
	}
}

func gateWarmup(m *vsModel, v *vsVerdict) (string, string) {
	if m.Capture == nil || !m.Capture.Warmup {
		return "", ""
	}
	why := fmt.Sprintf("the server had been up %.0f s", m.Capture.UptimeAtStart)
	if len(m.Capture.Restarts) > 0 {
		why = "the server restarted inside the capture"
	}
	if m.Capture.WarmupWhy != "" {
		why = m.Capture.WarmupWhy
	}
	return "warm-up", why + ", so its caches are still filling and miss rates describe the restart, not the workload"
}

func gateReadActivity(m *vsModel, v *vsVerdict) (string, string) {
	s := m.Series["bufferPool"]
	if s == nil {
		return "", ""
	}
	if req := seriesMedian(s, "readReqPerSec"); req < vsActivityReadReqs {
		return "activity", fmt.Sprintf("%s read requests/s, under the %d a miss ratio needs", compactNum(req), vsActivityReadReqs)
	}
	return "", ""
}

func gateLongQueryTime(m *vsModel, v *vsVerdict) (string, string) {
	if lqt, ok := m.varNum("long_query_time"); ok && lqt < 0.1 {
		return "activity", fmt.Sprintf("long_query_time=%gs, so nearly every statement counts as slow", lqt)
	}
	return "", ""
}

func gateRole(role string) vsGate {
	return func(m *vsModel, v *vsVerdict) (string, string) {
		if m.Capture == nil || m.Capture.Role == "" {
			return "", ""
		}
		r := m.Capture.Role
		if role == "replica" && (r == "replica" || m.Replica != nil) {
			return "", ""
		}
		if role == "galera" && r == "galera" {
			return "", ""
		}
		if role != "replica" && role != "galera" {
			return "", ""
		}
		return "role", "this server is a " + r + ", not a " + role
	}
}

// gatePersist holds a warning whose condition was not met in at least a third of the
// samples or for 10 consecutive seconds, whichever is less: a single second is a moment
// for the timeline, not a verdict.
func gatePersist(series, metric string, threshold float64) vsGate {
	return func(m *vsModel, v *vsVerdict) (string, string) {
		s := m.Series[series]
		if s == nil || len(s.Points) == 0 {
			return "", ""
		}
		frac, run := vsPersistence(s, metric, func(x float64) bool { return x >= threshold })
		if frac >= 1.0/3 || run >= 10 {
			return "", ""
		}
		return "persistence", fmt.Sprintf("at or above %s in %.0f%% of samples, longest run %d s", compactNum(threshold), frac*100, run)
	}
}

// vsPersistence: the share of samples meeting pred, and the longest consecutive run.
func vsPersistence(s *vsSeries, metric string, pred func(float64) bool) (float64, int) {
	n, hit, run, best := 0, 0, 0, 0
	for _, p := range s.Points {
		x, ok := p.V[metric]
		if !ok {
			continue
		}
		n++
		if pred(x) {
			hit++
			run++
			if run > best {
				best = run
			}
		} else {
			run = 0
		}
	}
	if n == 0 {
		return 0, 0
	}
	return float64(hit) / float64(n), best
}

// ---- relative thresholds ----

// vsReplicationThreads counts, per processlist sample, the threads that are "running" only
// because they are replication plumbing: a binlog dump thread on a source sits in
// Threads_running for as long as it is connected, and a replica's applier coordinator and
// workers do too. On the lab's idle source, 2 of its 4 running threads were dump threads.
func vsReplicationThreads(m *vsModel) float64 {
	n := 0.0
	if m.Capture != nil {
		n = m.Capture.ReplThreads
	}
	return n
}

// vsCPUs is the CPU count the capture saw (the host's, which in a container may be more
// than the server can use).
func vsCPUs(m *vsModel) float64 {
	if m.Capture != nil && m.Capture.CPUs > 0 {
		return float64(m.Capture.CPUs)
	}
	return 0
}

// vsThreadsRunning judges Threads_running against the CPUs and what the CPUs were doing:
// more running than CPUs with the CPUs busy is saturation; many running with the CPUs idle
// is waiting (locks, I/O, commit), which is a different diagnosis with a different fix.
func vsThreadsRunning(m *vsModel, running float64) (level, found, todo string) {
	cpus := vsCPUs(m)
	net := math.Max(running-vsReplicationThreads(m), 0)
	if cpus == 0 || net < 8 {
		return "", "", ""
	}
	busy := -1.0
	if m.CPU != nil && m.CPU.Overall != nil {
		busy = 100 - seriesMedian(m.CPU.Overall, "idle")
	}
	switch {
	case net >= 2*cpus && busy >= 80:
		return vsWarn, fmt.Sprintf("%.0f running (net of replication threads) on %.0f CPUs, %.0f%% busy", net, cpus, busy),
			"More statements are running than there are CPUs to run them, and the CPUs are busy: " +
				"each one waits its turn and every query slows. A pool that caps concurrency near " +
				"the CPU count usually raises total throughput; then look for the statements " +
				"examining far more rows than they return."
	case net >= cpus && busy >= 0 && busy < 30:
		return vsWarn, fmt.Sprintf("%.0f running (net of replication threads) on %.0f CPUs, only %.0f%% busy", net, cpus, busy),
			"Many statements are \"running\" but the CPUs are idle, so they are waiting — on a " +
				"lock, on I/O or on commit — not working. The processlist states and the lock " +
				"panels say on what; adding CPU would change nothing."
	}
	return "", "", ""
}

// vsHistorySlope is the history list's change per second over the capture. A large flat
// value is yesterday's problem; a rising one is happening now.
func vsHistorySlope(s *vsSeries) float64 {
	if s == nil || len(s.Points) < 2 {
		return 0
	}
	a, b := s.Points[0], s.Points[len(s.Points)-1]
	dt := float64(b.T - a.T)
	if dt <= 0 {
		return 0
	}
	return (b.V["value"] - a.V["value"]) / dt
}

// vsQuietAwait is the device's own await in its quieter seconds (the 10th percentile of
// samples that did any I/O): the baseline a busy second is judged against, instead of a
// fixed number that is slow for NVMe and fast for a network volume.
func vsQuietAwait(s *vsSeries) float64 {
	var xs []float64
	for _, p := range s.Points {
		if p.V["rKBs"]+p.V["wKBs"] <= 0 {
			continue
		}
		xs = append(xs, math.Max(p.V["rAwait"], p.V["wAwait"]))
	}
	if len(xs) == 0 {
		return 0
	}
	sort.Float64s(xs)
	return xs[len(xs)/10]
}

func vsHeldSummary(m *vsModel) string {
	var parts []string
	for _, h := range m.Held {
		parts = append(parts, h.ID+" ("+h.Gate+")")
	}
	return strings.Join(parts, ", ")
}

// gateSharedHost holds CPU findings when mysqld itself used a small share of the CPU time
// the host spent: the host is busy with something else (other containers, other servers),
// and nothing tuned in this server changes it. Measured on lab-sps, three servers on one
// 9-CPU VM: under load on the source, a replica's charts read "90% busy" while its own
// mysqld used about 1.4 CPUs of the 8 the host was burning.
func gateSharedHost(m *vsModel, v *vsVerdict) (string, string) {
	c := m.Capture
	if c == nil || c.MysqldShare <= 0 {
		return "", ""
	}
	if c.MysqldShare < vsSharedHostShare {
		return "shared host", fmt.Sprintf("in top's busy samples mysqld used %.0f%% of one CPU, %.0f%% of what the host's %d CPUs were spending — the rest was other processes",
			c.MysqldCPU, c.MysqldShare*100, c.CPUs)
	}
	return "", ""
}

const vsSharedHostShare = 0.3

// rateConfidence sets how sure each warning is. A finding a file states outright
// — a stopped thread, a refused connection, a pending lock, a line in the log, a full disk —
// is measured. A finding read from a rate or a ratio is likely, and strong when a second,
// independent signal in the same capture agrees: buffer-pool misses with InnoDB actually
// reading from storage; CPU busy with more statements running than CPUs; a lag with the
// replica's applier busy.
func rateConfidence(m *vsModel) {
	measured := map[string]bool{"replicationLag": true, "metadataLocks": true, "errorLog": true, "diskSpace": true,
		"checkpointAge": true, "historyList": true, "verdict:redo": true, "innodbTrx": true}
	set := func(id string, v *vsVerdict) {
		if v.Level != vsWarn && v.Level != vsCrit {
			return
		}
		switch {
		case measured[id]:
			v.Confidence, v.Why = "measured", "the capture states it"
		case id == "threads" && strings.Contains(v.Headline, "refused"):
			v.Confidence, v.Why = "measured", "Connection_errors_max_connections counted the refusals"
		case id == "bufferPoolPressure" || id == "purgeLag" || id == "applyScan" || id == "galeraConflicts" || id == "semiSync" || id == "groupReplication" || id == "flushing" || id == "threadPool" || id == "queryCache" || id == "myRocks":
			v.Confidence, v.Why = "measured", "the server's own counters state it, every second"
		case id == "disk":
			// InnoDB's own queue on the device agrees with the device's figures, or does not.
			if s := m.Series["ioPending"]; s != nil {
				if a := adviseIOPending(m); a != nil && a.Level == vsInfo {
					v.Confidence, v.Why = "strong", "InnoDB had I/O in flight on the device for much of the capture (Innodb_data_pending_*)"
				} else {
					v.Confidence, v.Why = "likely", "the device's figures alone: InnoDB itself had almost nothing in flight in any sample, so the load on the device may be another process's or another tenant's"
				}
			} else {
				v.Confidence, v.Why = "likely", "one signal; nothing in the capture contradicts it"
			}
		case (id == "bufferPoolReads" || id == "verdict:bufferPool") && m.Series["bpPressure"] != nil && seriesMean(m.Series["bpPressure"], "waitFree") >= 1:
			v.Confidence, v.Why = "strong", "threads were also waiting for a free page (Innodb_buffer_pool_wait_free)"
		case id == "bufferPoolReads" || id == "verdict:bufferPool":
			if s := m.Series["innodbIO"]; s != nil && seriesMedian(s, "read") >= 1<<20 {
				v.Confidence, v.Why = "strong", "InnoDB was also reading from storage (Innodb_data_read)"
			} else {
				v.Confidence, v.Why = "likely", "misses only: InnoDB read little from storage, so the page cache may be serving them"
			}
		case id == "cpu" || id == "verdict:saturation":
			if t, ok := m.Advisors["threads"]; ok && t.Level == vsWarn && strings.Contains(t.Headline, "running") {
				v.Confidence, v.Why = "strong", "more statements were running than there were CPUs"
			} else {
				v.Confidence, v.Why = "likely", "the host's CPU figures alone"
			}
		case id == "threads":
			v.Confidence, v.Why = "strong", "running threads and the CPUs' state agree"
		default:
			v.Confidence, v.Why = "likely", "one signal; nothing in the capture contradicts it"
		}
	}
	for k, v := range m.Advisors {
		set(k, &v)
		m.Advisors[k] = v
	}
	for i := range m.Verdicts {
		set("verdict:"+m.Verdicts[i].ID, &m.Verdicts[i])
	}
}
