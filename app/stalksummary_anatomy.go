package main

// stalksummary_anatomy.go — what kind of capture this is, read before anything is judged.
//
// A pt-stalk archive is 20 to 90 seconds of one server, and what those seconds mean depends
// on facts the charts do not show: whether the capture was taken on purpose by hand or fired
// by a trigger (and on what), whether it ran in one piece or in iterations with gaps between,
// whether the server restarted in the middle, what role it plays, and how much of the load
// on it was the capture itself. Every rule after this reads these facts first (the gates in
// stalksummary_gates.go), and the page shows them above everything else.
//
// Measured on Percona Server 9.7 with pt-stalk 3.7.2 (lab-sps, 2026-12-11): the `trigger`
// file says "Not stalking; collect triggered immediately" for --no-stalk and records the
// options it ran with; `output` holds the collectors' own errors (lsof missing, mysqladmin
// printing its help); `mysqladmin` holds one SHOW GLOBAL STATUS per second with Uptime in
// each, which is the server's own clock and the way to see a restart or a stall.

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// vsCapture is the capture's anatomy.
type vsCapture struct {
	// Mode: "sampled" (pt-stalk --no-stalk, or a DBCanvas capture), "triggered" (a
	// condition fired), or "" when the archive does not say.
	Mode    string     `json:"mode,omitempty"`
	Trigger *vsTrigger `json:"trigger,omitempty"`
	// Window is the seconds the capture covers, first sample to last (the host's clock).
	From       int64         `json:"from,omitempty"`
	To         int64         `json:"to,omitempty"`
	Iterations []vsIteration `json:"iterations,omitempty"`
	Gaps       []vsSpan      `json:"gaps,omitempty"`
	// Restarts are falls in Uptime between two status samples; Stalls are status samples
	// further apart than the second mysqladmin asked for; Resets are resets of the status
	// counters (FLUSH STATUS) between two samples.
	Restarts []vsSpan `json:"restarts,omitempty"`
	Stalls   []vsSpan `json:"stalls,omitempty"`
	Resets   []vsSpan `json:"resets,omitempty"`
	// Status is the status file as read: samples, variables, the ones the catalogue does
	// not have, and counters that went backwards. See statusvars.go.
	Status *vsStatusFacts `json:"status,omitempty"`
	// ClockOffset: seconds to add to this capture's times (the host's local time, read as if
	// UTC) to get UTC, when the capture says; ClockHow is where it says so.
	ClockOffset *int64 `json:"clockOffset,omitempty"`
	ClockHow    string `json:"clockHow,omitempty"`
	// States: performance_schema dropping data, the certificate's end, states that are wrong
	// whenever seen. See statusvars_events.go.
	States *vsStatusStates `json:"states,omitempty"`
	// Membership: this Galera member leaving its cluster, being a donor, or receiving an
	// IST inside the capture. See statusvars_transfer.go.
	Membership *vsMembership `json:"membership,omitempty"`
	// StatusEnded: the time status samples stopped, when that was well before the capture
	// was due to end (the server went away); 0 otherwise.
	StatusEnded int64 `json:"statusEnded,omitempty"`
	// UptimeAtStart is the server's Uptime at the first status sample, in seconds.
	UptimeAtStart float64 `json:"uptimeAtStart,omitempty"`
	Role          string  `json:"role,omitempty"`    // writer | replica | galera | group-replication | standalone
	RoleWhy       string  `json:"roleWhy,omitempty"` // the variables it was read from
	GaleraState   string  `json:"galeraState,omitempty"`
	Version       string  `json:"version,omitempty"`
	// Fork: "MariaDB" when the server is one. The catalogue and the rules are MySQL's,
	// Percona Server's and PXC's; what they share with MariaDB is read, the rest is kept.
	Fork        string `json:"fork,omitempty"`
	CPUs        int    `json:"cpus,omitempty"`
	ToolVersion string `json:"toolVersion,omitempty"`
	// Files: what the archive holds, which of those this page reads, and collectors that
	// failed (from `output`).
	FilesRead   []string `json:"filesRead,omitempty"`
	FilesUnread []string `json:"filesUnread,omitempty"`
	Collectors  []string `json:"collectorErrors,omitempty"`
	// OwnQPS is what the capture's own statements add to Questions per second (counted per
	// sample; see vsOwnLoad), and OwnHow how that was decided.
	OwnQPS float64 `json:"ownQps,omitempty"`
	OwnHow string  `json:"ownHow,omitempty"`
	// OtherPolling: statements a second of the kinds the collectors run (status, process
	// list) beyond what this capture explains: another monitor is polling the server.
	OtherPolling float64 `json:"otherPolling,omitempty"`
	// Warmup: the server started recently enough that its caches are still filling.
	Warmup    bool   `json:"warmup,omitempty"`
	WarmupWhy string `json:"warmupWhy,omitempty"`
	// ReplThreads: threads that count in Threads_running only because they exist — binlog
	// dump threads, the event scheduler, a replica's receiver/applier threads — averaged
	// over the processlist samples. Subtracted before Threads_running is judged.
	ReplThreads float64 `json:"replThreads,omitempty"`
	// MysqldCPU is mysqld's own CPU from the `top` samples (median, in % of one CPU), so the
	// page can tell a busy server from a busy host: on a host shared with other servers
	// (containers, a lab's three nodes on one VM) the CPU charts are the host's.
	MysqldCPU   float64 `json:"mysqldCpu,omitempty"`
	MysqldShare float64 `json:"mysqldShare,omitempty"`
	// ArchiveCut: the archive ended early (the error), so files after the cut are missing.
	// Clipped: members larger than what is read, read only in part.
	ArchiveCut string   `json:"archiveCut,omitempty"`
	Clipped    []string `json:"clipped,omitempty"`
}

type vsTrigger struct {
	Function  string `json:"function,omitempty"`
	Variable  string `json:"variable,omitempty"`
	Threshold string `json:"threshold,omitempty"`
	Cycles    string `json:"cycles,omitempty"`
	Match     string `json:"match,omitempty"`
	RunTime   string `json:"runTime,omitempty"`
	// Fired is the line that says what the variable read when the trigger fired.
	Fired string `json:"fired,omitempty"`
	Value string `json:"value,omitempty"`
	At    int64  `json:"at,omitempty"`
}

type vsIteration struct {
	Start   int64 `json:"start"`
	End     int64 `json:"end"`
	Samples int   `json:"samples"`
}

type vsSpan struct {
	From int64  `json:"from"`
	To   int64  `json:"to"`
	Note string `json:"note,omitempty"`
}

// vsWarmupSec: below this Uptime a server's buffer pool and caches are still filling, and
// cache rules are held. Ten minutes, unless the buffer pool load status says it is done.
const vsWarmupSec = 600

// vsKnownSuffixes are the files this page reads.
var vsKnownSuffixes = map[string]bool{
	"mpstat": true, "vmstat": true, "meminfo": true, "iostat": true, "mysqladmin": true,
	"innodbstatus1": true, "innodbstatus2": true, "slave-status": true, "replica-status": true,
	"processlist": true, "lock-waits": true, "transactions": true, "netstat_s": true,
	"log_error": true, "ps-locks-transactions": true, "netstat": true, "digests": true,
	"digests0": true, "variables": true, "pt-summary.out": true, "pt-mysql-summary.out": true,
	"trigger": true, "output": true,
}

var (
	vsOptRe     = regexp.MustCompile(`--([a-z-]+)=(\S*)`)
	vsFiredRe   = regexp.MustCompile(`Check results: (\w+)\(([^)]*)\)=(\S+?),`)
	vsStampRe   = regexp.MustCompile(`^(\d{4})_(\d{2})_(\d{2})_(\d{2})_(\d{2})_(\d{2})\s`)
	vsToolVerRe = regexp.MustCompile(`pt-stalk (\d+\.\d+\.\d+)`)
)

// vsReadAnatomy reads the anatomy from the archive's files and the status table.
func vsReadAnatomy(m *vsModel, by map[string][]namedFile, st *vsStatus) *vsCapture {
	c := &vsCapture{}
	c.ReplThreads = vsBackgroundThreads(by["processlist"])
	// CPUs is set further down; read top once it is.
	defer func() { c.MysqldCPU, c.MysqldShare = vsMysqldCPU(by["top"], c.CPUs) }()
	// The trigger and the options it ran with.
	for _, f := range by["trigger"] {
		for _, line := range strings.Split(string(f.data), "\n") {
			if strings.Contains(line, "Not stalking") {
				c.Mode = "sampled"
			}
			if strings.Contains(line, "ran with") || strings.Contains(line, "Starting ") {
				t := c.Trigger
				if t == nil {
					t = &vsTrigger{}
				}
				for _, mm := range vsOptRe.FindAllStringSubmatch(line, -1) {
					switch mm[1] {
					case "function":
						t.Function = mm[2]
					case "variable":
						t.Variable = mm[2]
					case "threshold":
						t.Threshold = mm[2]
					case "cycles":
						t.Cycles = mm[2]
					case "match":
						t.Match = mm[2]
					case "run-time":
						t.RunTime = mm[2]
					}
				}
				c.Trigger = t
			}
			if mm := vsFiredRe.FindStringSubmatch(line); mm != nil {
				if c.Trigger == nil {
					c.Trigger = &vsTrigger{}
				}
				c.Mode = "triggered"
				c.Trigger.Fired = strings.TrimSpace(line[len(line)-len(strings.TrimLeft(line, "0123456789_ ")):])
				c.Trigger.Value = mm[3]
				if s := vsStampRe.FindStringSubmatch(line); s != nil {
					c.Trigger.At = mustTime(s[1:]).Unix()
				}
			}
		}
	}
	if c.Mode == "sampled" && c.Trigger != nil {
		// A sampled capture has no condition; keep only how long it ran.
		c.Trigger = &vsTrigger{RunTime: c.Trigger.RunTime}
	}
	if c.Mode == "" && c.Trigger != nil && c.Trigger.Function != "" {
		c.Mode = "triggered"
	}
	// Collector failures and the tool's version.
	for _, key := range []string{"output", "pt-stalk.log", "capture-errors.log"} {
		for _, f := range by[key] {
			for _, line := range strings.Split(string(f.data), "\n") {
				l := strings.TrimSpace(line)
				if mm := vsToolVerRe.FindStringSubmatch(l); mm != nil && c.ToolVersion == "" {
					c.ToolVersion = mm[1]
				}
				low := strings.ToLower(l)
				switch {
				case strings.HasPrefix(l, "-") || strings.HasPrefix(line, " "):
					// Option help: a client printed its usage (below), not an error each.
				case strings.Contains(low, "command not found"):
					c.Collectors = append(c.Collectors, l)
				case strings.HasPrefix(low, "usage: ") && strings.Contains(low, "mysqladmin"):
					c.Collectors = append(c.Collectors, "mysqladmin printed its usage: one of pt-stalk's mysqladmin calls is not accepted by this version (the per-second status still ran)")
				case strings.Contains(low, "error 1045") || strings.Contains(low, "error 2002") || strings.Contains(low, "error 2003") ||
					strings.Contains(low, "error 2013") || strings.Contains(low, "access denied"):
					c.Collectors = append(c.Collectors, l)
				}
			}
		}
	}
	c.Collectors = vsDedupe(c.Collectors, 8)

	// Iterations: one per file-name stamp that carries a status file.
	var its []vsIteration
	for _, f := range by["mysqladmin"] {
		if f.ts.IsZero() {
			continue
		}
		its = append(its, vsIteration{Start: f.ts.Unix()})
	}
	sort.Slice(its, func(i, j int) bool { return its[i].Start < its[j].Start })
	for i := range its {
		lo, hi := its[i].Start, int64(1<<62)
		if i+1 < len(its) {
			hi = its[i+1].Start
		}
		for k := 0; k < st.N(); k++ {
			if t := st.T(k); t >= lo && t < hi {
				its[i].Samples++
				if t > its[i].End {
					its[i].End = t
				}
			}
		}
		if its[i].End == 0 {
			its[i].End = its[i].Start
		}
	}
	c.Iterations = its
	for i := 1; i < len(its); i++ {
		if its[i].Start-its[i-1].End > 2 {
			c.Gaps = append(c.Gaps, vsSpan{From: its[i-1].End, To: its[i].Start, Note: "between iterations"})
		}
	}
	nSt := st.N()
	up := st.Col("Uptime")
	if nSt > 0 {
		c.From, c.To = st.T(0), st.T(nSt-1)
		c.UptimeAtStart = up.val(0)
	} else if t := earliestTS(by); !t.IsZero() {
		c.From = t.Unix()
	}
	for i := 1; i < nSt; i++ {
		if st.Restart(i) {
			c.Restarts = append(c.Restarts, vsSpan{From: st.T(i - 1), To: st.T(i),
				Note: "Uptime fell from " + strconv.FormatFloat(up.val(i-1), 'f', 0, 64) + " to " + strconv.FormatFloat(up.val(i), 'f', 0, 64)})
		}
		if st.Gap(i) >= 2 && !st.First(i) {
			c.Stalls = append(c.Stalls, vsSpan{From: st.T(i - 1), To: st.T(i),
				Note: "no status sample for " + strconv.FormatFloat(st.Gap(i), 'f', 0, 64) + " s"})
		}
		// The counters were reset (FLUSH STATUS): Uptime_since_flush_status fell while the
		// server kept running. No rate is taken across these two samples.
		if st.Reset(i) {
			fl := st.Col("Uptime_since_flush_status")
			c.Resets = append(c.Resets, vsSpan{From: st.T(i - 1), To: st.T(i),
				Note: "Uptime_since_flush_status fell from " + strconv.FormatFloat(fl.val(i-1), 'f', 0, 64) + " to " + strconv.FormatFloat(fl.val(i), 'f', 0, 64) + " while Uptime kept rising"})
		}
	}
	c.Status = st.Facts()
	if off, how, ok := vsClockOffset(by, st); ok {
		c.ClockOffset, c.ClockHow = &off, how
	}
	c.States = vsReadStatusStates(st)
	c.Membership = m.membership
	// Status samples that stop before the capture was due to end: mysqladmin exits when the
	// server goes away (lab p-kill9: samples stop at the kill, and the 44 s after it, the
	// restart included, are not in the file). The other collectors kept going; the error log
	// says what happened.
	if c.Trigger != nil && len(its) > 0 && nSt > 0 {
		if rt, err := strconv.Atoi(strings.TrimSuffix(c.Trigger.RunTime, "s")); err == nil && rt > 0 {
			due := its[len(its)-1].Start + int64(rt)
			if c.To < due-5 {
				c.StatusEnded = c.To
				c.Stalls = append(c.Stalls, vsSpan{From: c.To, To: due,
					Note: "status samples stop " + strconv.FormatInt(due-c.To, 10) + " s before the capture was due to end: the server stopped answering"})
			}
		}
	}
	// Warm-up: started recently, or restarted inside the capture.
	if len(c.Restarts) > 0 || (c.UptimeAtStart > 0 && c.UptimeAtStart < vsWarmupSec) {
		c.Warmup = true
		if st := m.vars["innodb_buffer_pool_load_at_startup"]; st == "ON" {
			// A pool loaded from its dump is warm once the load is done; the status line
			// says so in innodbstatus or the error log, which this does not read yet.
			c.Warmup = c.UptimeAtStart < 120 || len(c.Restarts) > 0
		}
	}
	// Whatever Uptime says, the pool is warming while the server says it is still loading it
	// (a large pool takes many minutes). "load completed" is not the reverse: a server
	// started for the first time completes a load of nothing.
	if txt, ok := st.Text("Innodb_buffer_pool_load_status", nSt-1); ok && strings.Contains(txt, "Load") && !strings.Contains(txt, "completed") && !strings.Contains(txt, "not started") {
		c.Warmup = true
		c.WarmupWhy = "the buffer pool was still loading: " + txt
	}

	// Role, version, CPUs.
	c.Version = m.vars["version"]
	if strings.Contains(strings.ToLower(c.Version+" "+m.vars["version_comment"]), "mariadb") {
		c.Fork = "MariaDB"
	}
	c.Role, c.RoleWhy, c.GaleraState = vsRole(m, by, st)
	if m.CPU != nil {
		c.CPUs = len(m.CPU.Order)
	}

	// Files present, read and not read.
	seen := map[string]bool{}
	for suf := range by {
		if seen[suf] || suf == "" {
			continue
		}
		seen[suf] = true
		if vsKnownSuffixes[suf] {
			c.FilesRead = append(c.FilesRead, suf)
		} else {
			c.FilesUnread = append(c.FilesUnread, suf)
		}
	}
	sort.Strings(c.FilesRead)
	sort.Strings(c.FilesUnread)

	c.OwnQPS, c.OwnHow, c.OtherPolling = vsOwnLoad(m, st)
	return c
}

// vsRole reads what this server is from its variables and status.
func vsRole(m *vsModel, by map[string][]namedFile, st *vsStatus) (role, why, galera string) {
	last := st.N() - 1 // the last sample; a variable it does not have reads 0
	if strings.EqualFold(m.vars["wsrep_on"], "ON") || st.Val("wsrep_cluster_size", last) > 0 {
		galera = vsGaleraStateName(st.Val("wsrep_local_state", last))
		return "galera", "wsrep_on is ON", galera
	}
	if strings.EqualFold(m.vars["group_replication_single_primary_mode"], "ON") && m.vars["group_replication_group_name"] != "" {
		return "group-replication", "group_replication_group_name is set", ""
	}
	replica := false
	for _, key := range []string{"replica-status", "slave-status"} {
		for _, f := range by[key] {
			t := string(f.data)
			if strings.Contains(t, "Replica_IO_Running") || strings.Contains(t, "Slave_IO_Running") {
				replica = true
			}
		}
	}
	ro := strings.EqualFold(m.vars["read_only"], "ON") || strings.EqualFold(m.vars["super_read_only"], "ON")
	switch {
	case replica && ro:
		return "replica", "replication is configured and read_only is ON", ""
	case replica:
		return "replica", "replication is configured (read_only is OFF: writes on a replica are possible)", ""
	case ro:
		return "standalone", "read_only is ON and no replication is configured", ""
	}
	// Either plugin's name: the older Rpl_semi_sync_master_clients is found through its alias.
	if st.Val("Rpl_semi_sync_source_clients", last) > 0 {
		return "writer", "semi-synchronous replicas are connected", ""
	}
	return "writer", "read_only is OFF and no replication is configured here (replicas may still read from it)", ""
}

// vsGaleraStateName names wsrep_local_state.
func vsGaleraStateName(v float64) string {
	switch int(v) {
	case 1:
		return "Joining"
	case 2:
		return "Donor/Desynced"
	case 3:
		return "Joined"
	case 4:
		return "Synced"
	}
	return ""
}

// vsCaptureOwnQPSMeasured is what one round of pt-stalk 3.7's collectors adds to Questions
// on an idle Percona Server 9.7 (lab-sps q-idle, 2026-12-11). It is the figure used when the
// status file cannot count the rounds.
const vsCaptureOwnQPSMeasured = 70.0

// vsOwnLoad is the capture's own statements per second (the median of what was counted in
// each sample), how that was counted, and how many statements a second of the collectors'
// kinds came from something else polling the server.
func vsOwnLoad(m *vsModel, st *vsStatus) (qps float64, how string, other float64) {
	if s := m.Series["ownLoad"]; s != nil && st.N() > 1 {
		o := st.Own()
		own, how := seriesMedian(s, "questions"), o.How
		// The measured round is Percona Server 9.7's. Where this server's quietest second
		// shows a round costing less, the share is fitted to it (roundScale).
		if sc := st.roundScale("Questions"); sc < 0.95 {
			how += fmt.Sprintf("; on this server a round asks about %.0f statements, not the %.0f measured on Percona Server 9.7, and the share is fitted to that", sc*vsCaptureOwnQPSMeasured, vsCaptureOwnQPSMeasured)
		}
		return own, how, math.Round(o.Other*10) / 10
	}
	return vsCaptureOwnQPSMeasured, "estimated from an idle lab server: pt-stalk's own status, process-list, InnoDB and lock queries", 0
}

func vsDedupe(in []string, max int) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) == max {
			break
		}
	}
	return out
}

// vsClock formats a capture time (the host's own clock, read as written) as HH:MM:SS.
func vsClock(t int64) string { return time.Unix(t, 0).UTC().Format("15:04:05") }

// vsBackgroundThreads averages, over the processlist samples, the threads that are never
// idle by construction: Binlog Dump (one per connected replica), the event scheduler
// (Daemon), and a replica's own threads (Command "Connect", user "system user").
func vsBackgroundThreads(files []namedFile) float64 {
	samples, n := 0, 0
	for _, f := range files {
		user := ""
		for _, line := range strings.Split(string(f.data), "\n") {
			l := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(l, "TS "):
				samples++
			case strings.HasPrefix(l, "User:"):
				user = strings.TrimSpace(l[5:])
			case strings.HasPrefix(l, "Command:"):
				c := strings.TrimSpace(l[8:])
				if strings.HasPrefix(c, "Binlog Dump") || c == "Daemon" || (c == "Connect" && user == "system user") {
					n++
				}
			}
		}
	}
	if samples == 0 {
		return 0
	}
	return math.Round(float64(n)/float64(samples)*10) / 10
}

// vsMysqldCPU reads top's samples: for each, mysqld's %CPU and the host's busy share from
// the "%Cpu(s)" line. It returns mysqld's median %CPU and its median share of the host's
// busy CPU time, both over the samples where the host was at least half busy (the moments a
// CPU finding is about); zeros when there are too few such samples.
func vsMysqldCPU(files []namedFile, cpus int) (cpu, share float64) {
	var cpusX, shares []float64
	for _, f := range files {
		col := -1
		busy := -1.0
		for _, line := range strings.Split(string(f.data), "\n") {
			fs := strings.Fields(line)
			if strings.HasPrefix(line, "%Cpu(s):") {
				// Busy is working time: idle and iowait are both time the CPU did nothing.
				idle, wait := -1.0, 0.0
				for i := 1; i+1 < len(fs); i++ {
					switch strings.TrimSuffix(fs[i+1], ",") {
					case "id":
						idle = num(fs[i])
					case "wa":
						wait = num(fs[i])
					}
				}
				if idle >= 0 {
					busy = 100 - idle - wait
				}
				continue
			}
			if len(fs) > 8 && fs[0] == "PID" {
				for i, h := range fs {
					if h == "%CPU" {
						col = i
					}
				}
				continue
			}
			if col >= 0 && len(fs) > col && fs[len(fs)-1] == "mysqld" && busy >= 50 && cpus > 0 {
				if v, err := strconv.ParseFloat(fs[col], 64); err == nil {
					cpusX = append(cpusX, v)
					shares = append(shares, v/(busy*float64(cpus)))
				}
			}
		}
	}
	if len(cpusX) < 3 {
		return 0, 0
	}
	sort.Float64s(cpusX)
	sort.Float64s(shares)
	return cpusX[len(cpusX)/2], shares[len(shares)/2]
}

var vsTSEpochRe = regexp.MustCompile(`(?m)^TS\s+(\d+)\.\d+\s+(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})`)

// vsClockOffset finds what to add to the capture's own times to get UTC. The capture's
// times are the host's local time; two things in it carry UTC as well: pt-stalk's "TS" line
// at the head of each per-second sample (the epoch beside the local time), and, in the
// status file, Deprecated_use_i_s_processlist_last_timestamp (microseconds since the epoch,
// set every second by pt-stalk's own process-list query).
func vsClockOffset(by map[string][]namedFile, st *vsStatus) (int64, string, bool) {
	snap := func(d int64) int64 { // a time zone is a multiple of 15 minutes
		if r := int64(math.Round(float64(d)/900)) * 900; absI64(d-r) <= 90 {
			return r
		}
		return d
	}
	for _, suf := range []string{"processlist", "netstat", "vmstat", "iostat", "mpstat", "df", "meminfo"} {
		for _, f := range by[suf] {
			head := f.data
			if len(head) > 4096 {
				head = head[:4096]
			}
			if mm := vsTSEpochRe.FindSubmatch(head); mm != nil {
				epoch, _ := strconv.ParseInt(string(mm[1]), 10, 64)
				if local, err := time.Parse("2006-01-02 15:04:05", string(mm[2])); err == nil && epoch > 0 {
					return snap(epoch - local.Unix()), "pt-stalk's TS lines carry the epoch beside the local time (" + suf + ")", true
				}
			}
		}
	}
	c := st.Col("Deprecated_use_i_s_processlist_last_timestamp")
	var ds []int64
	for i := 1; i < st.N(); i++ {
		a, okA := c.at(i - 1)
		b, okB := c.at(i)
		if okA && okB && b > a && !st.Restart(i) { // set within the last second
			ds = append(ds, int64(b/1e6)-st.T(i))
		}
	}
	if len(ds) >= 3 {
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		return snap(ds[len(ds)/2]), "the status file's own UTC timestamp (Deprecated_use_i_s_processlist_last_timestamp), set every second by the capture's process-list query", true
	}
	return 0, "", false
}
