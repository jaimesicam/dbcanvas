package main

// Query Runner — what is taken from inside a server process, and what is done to its node.
//
// Stacks (PMP), a live core and a fatal core (spec 7.5) show what a server's threads are
// doing where no SQL source can. Faults (a slow disk, a frozen filesystem, a suspended
// device, a stopped process) put a server in the state a customer's capture shows, so the
// run's lanes and evidence can be read against a known cause (B5, "Frozen server").
//
// Every node command goes through the engine's exec, as POST …/nodes/{nid}/exec does, so a
// container node and a VM node are handled alike. A fault that is applied is always undone:
// at its hold time, at Stop, at the run's end, and by a watchdog started on the node itself,
// which undoes it a minute after its hold time even if DBCanvas is gone by then.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// qrFault is one fault a scenario applies to a node.
type qrFault struct {
	At      float64 `json:"at" yaml:"at"`                             // seconds from the run's start
	Node    string  `json:"node" yaml:"node"`                         // a card's id (its server) or a server key "stackId/nodeId"
	Kind    string  `json:"kind" yaml:"kind"`                         // delay | fsfreeze | dmsuspend | sigstop
	HoldS   float64 `json:"holdS" yaml:"holdS"`                       // how long it is applied
	ReadMs  int     `json:"readMs,omitempty" yaml:"readMs,omitempty"` // delay only
	WriteMs int     `json:"writeMs,omitempty" yaml:"writeMs,omitempty"`
	// UntilLog ends the fault early when the server's error log gets a line holding this
	// text (MY-012872, the fatal semaphore wait), so a crashed server restarts at once.
	UntilLog string `json:"untilLog,omitempty" yaml:"untilLog,omitempty"`
	// Confirm is the server's name, typed for this run. A scenario file never carries it
	// (decision 7: a fault is never part of a preset's automatic run), so every run that
	// applies a fault was asked for one by one.
	Confirm string `json:"confirm,omitempty" yaml:"-"`
}

const (
	qrFaultMaxHoldS     = 1800
	qrFaultWatchdogPadS = 60
	qrDMName            = "dbcanvas-qr-data"
	qrSlowDiskDir       = "/var/lib/dbcanvas-qr"
	qrCoreDir           = "/var/tmp/dbcanvas-qr-core"
)

var qrFaultKinds = map[string]string{
	"delay":     "slow the data disk",
	"fsfreeze":  "freeze the data filesystem",
	"dmsuspend": "suspend the data disk",
	"sigstop":   "stop the server process (SIGSTOP)",
}

// qrFaultTarget is the node a fault or a take acts on.
type qrFaultTarget struct {
	key     string
	label   string
	engine  string
	stackID int64
	nodeID  string
}

// qrAppliedFault is one fault's life in a run.
type qrAppliedFault struct {
	f      qrFault
	t      qrFaultTarget
	state  string // pending | applied | undone | failed | skipped
	atMs   int64
	undoMs int64
	msg    string
}

// qrFaultView is a fault as the page shows it.
type qrFaultView struct {
	Kind    string  `json:"kind"`
	What    string  `json:"what"`
	Server  string  `json:"server"`
	At      float64 `json:"at"`
	HoldS   float64 `json:"holdS"`
	State   string  `json:"state"`
	AtMs    int64   `json:"atMs,omitempty"`
	UndoMs  int64   `json:"undoMs,omitempty"`
	Message string  `json:"message,omitempty"`
}

// qrFaultState is a run's applied faults and their watchdogs.
type qrFaultState struct {
	mu     sync.Mutex
	list   []*qrAppliedFault
	done   chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
	takes  []qrTakeResult
	takeMu sync.Mutex
}

// ---- validation ----

// qrValidateFaults checks a scenario's faults against its cards, before any target is
// resolved: shape, ranges and the confirmation each run must carry.
func qrValidateFaults(faults []qrFault, cards []qrCardSpec) qrProblems {
	var p qrProblems
	for i, f := range faults {
		field := fmt.Sprintf("faults[%d]", i)
		if _, ok := qrFaultKinds[f.Kind]; !ok {
			p = append(p, qrProblem{Field: field + ".kind", Message: "delay, fsfreeze, dmsuspend or sigstop"})
		}
		if f.At < 0 || f.At > qrMaxTimeLimitS {
			p = append(p, qrProblem{Field: field + ".at", Message: fmt.Sprintf("between 0 and %d seconds from the run's start", qrMaxTimeLimitS)})
		}
		if f.HoldS <= 0 || f.HoldS > qrFaultMaxHoldS {
			p = append(p, qrProblem{Field: field + ".holdS", Message: fmt.Sprintf("between 0 and %d seconds", qrFaultMaxHoldS)})
		}
		if f.Kind == "delay" {
			if f.ReadMs < 0 || f.WriteMs < 0 || f.ReadMs > 10000 || f.WriteMs > 10000 || f.ReadMs+f.WriteMs == 0 {
				p = append(p, qrProblem{Field: field + ".writeMs", Message: "a read or write delay between 1 and 10000 ms"})
			}
		}
		if f.Node == "" {
			p = append(p, qrProblem{Field: field + ".node", Message: "the card whose server it applies to"})
		} else if !strings.Contains(f.Node, "/") && qrFindSpec(cards, f.Node) == nil {
			p = append(p, qrProblem{Field: field + ".node", Message: fmt.Sprintf("no card %q", f.Node)})
		}
	}
	return p
}

// faultTargets resolves each fault's node and checks what only a resolved target can
// tell: that the node can take the fault, and that the run carries its confirmation.
func (run *qrRun) faultTargets(faults []qrFault) ([]qrFaultTarget, qrProblems) {
	var p qrProblems
	out := make([]qrFaultTarget, len(faults))
	for i, f := range faults {
		field := fmt.Sprintf("faults[%d]", i)
		t, err := run.faultTarget(f.Node)
		if err != nil {
			p = append(p, qrProblem{Field: field + ".node", Message: err.Error()})
			continue
		}
		out[i] = t
		if strings.TrimSpace(f.Confirm) != t.label {
			p = append(p, qrProblem{Field: field + ".confirm",
				Message: fmt.Sprintf("this run will %s on %s: type the server's name, %s, to confirm it for this run", qrFaultKinds[f.Kind], t.label, t.label)})
		}
		if f.Kind != "sigstop" {
			vm, err := run.app.qrNodeIsVM(t.stackID, t.nodeID)
			if err != nil {
				p = append(p, qrProblem{Field: field + ".node", Message: err.Error()})
			} else if !vm {
				p = append(p, qrProblem{Field: field + ".kind",
					Message: fmt.Sprintf("%s is a container node: its disk is the Docker host's, so only sigstop can be used there. Use a VM node", t.label)})
			}
		}
	}
	return out, p
}

// faultTarget finds a fault's server: a card's, or a server key.
func (run *qrRun) faultTarget(ref string) (qrFaultTarget, error) {
	for _, c := range run.cards {
		if c.spec.ID == ref || strings.EqualFold(c.label, ref) || c.target.key == ref {
			if c.spec.Skip {
				return qrFaultTarget{}, fmt.Errorf("%s is skipped in this run", c.label)
			}
			return qrFaultTargetOf(c)
		}
	}
	return qrFaultTarget{}, fmt.Errorf("no card or server %q in this run", ref)
}

func qrFaultTargetOf(c *qrCard) (qrFaultTarget, error) {
	if c.target.proxy {
		return qrFaultTarget{}, fmt.Errorf("%s is a proxy: a fault acts on a database node", c.target.label)
	}
	if c.target.k8s != nil {
		return qrFaultTarget{}, fmt.Errorf("%s runs in Kubernetes: faults act on a DBCanvas node", c.target.label)
	}
	node, _ := aioSplitTarget(c.spec.NodeID)
	return qrFaultTarget{key: c.target.key, label: c.target.label, engine: c.target.engine, stackID: c.spec.StackID, nodeID: node}, nil
}

// qrCheckFaults is the check qrNewRun makes once the cards' targets are resolved.
func (run *qrRun) qrCheckFaults() qrProblems {
	if len(run.sc.Faults) == 0 {
		return nil
	}
	p := qrValidateFaults(run.sc.Faults, run.spec)
	if p.blocking() {
		return p
	}
	_, q := run.faultTargets(run.sc.Faults)
	return append(p, q...)
}

// ---- applying ----

// faultsStart arms the scenario's faults when the run's cards start.
func (run *qrRun) faultsStart() {
	faults := run.sc.Faults
	if len(faults) == 0 {
		return
	}
	targets, p := run.faultTargets(faults)
	st := &qrFaultState{done: make(chan struct{})}
	run.mu.Lock()
	run.faults = st
	run.mu.Unlock()
	for i, f := range faults {
		af := &qrAppliedFault{f: f, t: targets[i], state: "pending"}
		st.list = append(st.list, af)
		if p.blocking() {
			af.state, af.msg = "skipped", p.Error()
			continue
		}
		st.wg.Add(1)
		go run.runFault(st, af)
	}
}

func (run *qrRun) runFault(st *qrFaultState, af *qrAppliedFault) {
	defer st.wg.Done()
	wait := time.Until(run.start.Add(time.Duration(af.f.At * float64(time.Second))))
	select {
	case <-st.done:
		run.setFault(af, "skipped", "the run ended before its time", 0)
		return
	case <-time.After(wait):
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	out, err := run.app.qrNodeScript(ctx, af.t.stackID, af.t.nodeID, qrFaultApplyScript(af.f, af.t.engine), 90*time.Second)
	cancel()
	if err != nil {
		run.setFault(af, "failed", err.Error(), 0)
		run.addNote("Fault %s on %s did not apply: %v", af.f.Kind, af.t.label, err)
		return
	}
	run.setFault(af, "applied", strings.TrimSpace(out), time.Since(run.start).Milliseconds())
	hold := time.After(time.Duration(af.f.HoldS * float64(time.Second)))
	var tick <-chan time.Time
	var logPath string
	var base int
	if af.f.UntilLog != "" {
		logPath, base = run.faultLogBaseline(af)
		if logPath != "" {
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			tick = t.C
		}
	}
	for {
		select {
		case <-st.done:
		case <-hold:
		case <-tick:
			if n := run.faultLogCount(af, logPath); n > base {
				run.addNote("Fault %s on %s ended early: the error log has %q.", af.f.Kind, af.t.label, af.f.UntilLog)
			} else {
				continue
			}
		}
		break
	}
	run.undoFault(af)
}

func (run *qrRun) setFault(af *qrAppliedFault, state, msg string, atMs int64) {
	st := run.faults
	st.mu.Lock()
	defer st.mu.Unlock()
	af.state, af.msg = state, qrClip(msg, 600)
	if state == "applied" && atMs > 0 {
		af.atMs = atMs
	}
	if state == "undone" {
		af.undoMs = atMs
	}
}

// undoFault undoes one fault, once.
func (run *qrRun) undoFault(af *qrAppliedFault) {
	st := run.faults
	st.mu.Lock()
	if af.state != "applied" {
		st.mu.Unlock()
		return
	}
	af.state = "undoing"
	st.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var err error
	for try := 0; try < 3; try++ {
		if _, err = run.app.qrNodeScript(ctx, af.t.stackID, af.t.nodeID, qrFaultUndoScript(af.f, af.t.engine), 60*time.Second); err == nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		run.setFault(af, "applied", "undo failed (the node's watchdog undoes it a minute after its hold time): "+err.Error(), 0)
		run.addNote("Undoing %s on %s failed: %v. The watchdog on the node undoes it.", af.f.Kind, af.t.label, err)
		return
	}
	run.setFault(af, "undone", "", time.Since(run.start).Milliseconds())
}

// faultsStop undoes every fault still applied, at the run's end or Stop.
func (run *qrRun) faultsStop() {
	run.mu.Lock()
	st := run.faults
	run.mu.Unlock()
	if st == nil {
		return
	}
	st.once.Do(func() { close(st.done) })
	st.mu.Lock()
	list := append([]*qrAppliedFault(nil), st.list...)
	st.mu.Unlock()
	var wg sync.WaitGroup
	for _, af := range list {
		wg.Add(1)
		go func(af *qrAppliedFault) { defer wg.Done(); run.undoFault(af) }(af)
	}
	wg.Wait()
}

// faultsView is the run's faults for the snapshot.
func (run *qrRun) faultsView() []qrFaultView {
	run.mu.Lock()
	st := run.faults
	run.mu.Unlock()
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []qrFaultView
	for _, af := range st.list {
		out = append(out, qrFaultView{Kind: af.f.Kind, What: qrFaultKinds[af.f.Kind], Server: af.t.label, At: af.f.At,
			HoldS: af.f.HoldS, State: af.state, AtMs: af.atMs, UndoMs: af.undoMs, Message: af.msg})
	}
	return out
}

// ---- node scripts ----

// qrServerPreamble finds the server's process and data directory on the node:
// SVC (the systemd unit, when there is one), PID, PIDS (every process of the server) and D.
const qrServerPreamble = `ENGINE=${ENGINE:-mysql}
if [ "$ENGINE" = postgres ]; then
  PID=$(pgrep -o -x postgres || pgrep -o -x postmaster)
  PIDS=$(pgrep -x postgres | tr '\n' ' ')
  D=$(ps -o args= -p "$PID" 2>/dev/null | sed -n 's/.* -D *\([^ ]*\).*/\1/p')
  [ -n "$D" ] || D=$(ls -d /var/lib/pgsql/*/data /var/lib/postgresql/*/main 2>/dev/null | head -1)
  SVC=$(systemctl list-units --type=service --state=active --no-legend 'postgresql*' 2>/dev/null | awk '{print $1; exit}')
  PGREADY=$(command -v pg_isready || ls /usr/pgsql-*/bin/pg_isready /usr/lib/postgresql/*/bin/pg_isready 2>/dev/null | head -1)
else
  PID=$(pidof mysqld 2>/dev/null | awk '{print $1}')
  PIDS=$PID
  D=$(my_print_defaults mysqld 2>/dev/null | sed -n 's/^--datadir=//p' | tail -1)
  [ -n "$D" ] || D=/var/lib/mysql
  SVC=$(systemctl list-unit-files --no-legend mysqld.service mysql.service 2>/dev/null | awk '{print $1; exit}')
fi
D=${D%/}
S=` + qrSlowDiskDir + `
`

// qrFaultApplyScript applies one fault and starts its watchdog on the node.
func qrFaultApplyScript(f qrFault, engine string) string {
	hold := int(math.Ceil(f.HoldS)) + qrFaultWatchdogPadS
	var apply, check string
	switch f.Kind {
	case "sigstop":
		check = `[ -n "$PIDS" ] || { echo "the server process is not running"; exit 1; }`
		apply = `kill -STOP $PIDS && echo "stopped $PIDS"`
	case "fsfreeze":
		check = `M=$(findmnt -n -o TARGET --target "$D")
case "$M" in /|/var|/usr|/home|/boot|/tmp|"") echo "the data directory $D is on $M, not a filesystem of its own: freezing it would freeze the node. Prepare a slow disk for it first"; exit 1;; esac`
		apply = `fsfreeze -f "$M" && echo "froze $M"`
	case "dmsuspend":
		check = `dmsetup info ` + qrDMName + ` >/dev/null 2>&1 || { echo "no prepared data disk (` + qrDMName + `): prepare a slow disk first"; exit 1; }`
		apply = `dmsetup suspend --nolockfs ` + qrDMName + ` && echo "suspended ` + qrDMName + `"`
	case "delay":
		check = `[ -f $S/state ] || { echo "no prepared data disk: prepare a slow disk first"; exit 1; }
. $S/state`
		apply = qrDMTable(f.ReadMs, f.WriteMs) + ` && echo "data disk delay ` + strconv.Itoa(f.ReadMs) + ` ms read, ` + strconv.Itoa(f.WriteMs) + ` ms write"`
	}
	return "ENGINE=" + engine + "\n" + qrServerPreamble + check + "\n" +
		qrWatchdog(f, hold) + "\n" + apply + "\n"
}

// qrFaultUndoScript undoes one fault; undoing one that is not applied does nothing.
func qrFaultUndoScript(f qrFault, engine string) string {
	return "ENGINE=" + engine + "\n" + qrServerPreamble + qrUndoCmd(f) + "\n" +
		`pkill -f "$S/watchdog-` + f.Kind + `.sh" 2>/dev/null; rm -f "$S/watchdog-` + f.Kind + `.sh"; true` + "\n"
}

func qrUndoCmd(f qrFault) string {
	switch f.Kind {
	case "sigstop":
		return `[ -n "$PIDS" ] && kill -CONT $PIDS; true`
	case "fsfreeze":
		return `M=$(findmnt -n -o TARGET --target "$D"); fsfreeze -u "$M" 2>/dev/null; true`
	case "dmsuspend":
		return `dmsetup resume ` + qrDMName + ` 2>/dev/null; true`
	case "delay":
		return `[ -f $S/state ] && . $S/state && ` + qrDMTable(0, 0) + `; true`
	}
	return "true"
}

// qrDMTable loads a new dm-delay table on the prepared data disk, live (reload + resume).
func qrDMTable(readMs, writeMs int) string {
	return fmt.Sprintf(`SECT=$(blockdev --getsz "$LOOP") && echo "0 $SECT delay $LOOP 0 %d $LOOP 0 %d" | dmsetup reload `+qrDMName+` && dmsetup resume `+qrDMName, readMs, writeMs)
}

// qrWatchdog writes, then starts detached from the exec, a script that undoes the fault
// after holdS: if DBCanvas stops or loses the node, the node puts itself right anyway.
func qrWatchdog(f qrFault, holdS int) string {
	w := "$S/watchdog-" + f.Kind + ".sh"
	return fmt.Sprintf(`mkdir -p $S
pkill -f "%[1]s" 2>/dev/null
{ printf 'PIDS="%%s"; D="%%s"; S="%%s"; LOOP="%%s"\n' "$PIDS" "$D" "$S" "$LOOP"
  echo "sleep %[2]d"
  cat <<'DBCANVAS_QR_WD'
%[3]s
rm -f "$0"
DBCANVAS_QR_WD
} > %[1]s
nohup setsid sh %[1]s >/dev/null 2>&1 </dev/null &`, w, holdS, qrUndoCmd(f))
}

// ---- the node ----

// qrNodeDeployment is a running node of a stack, and the engine that runs it.
func (a *App) qrNodeDeployment(stackID int64, nodeID string) (Stack, Deployment, error) {
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return st, Deployment{}, fmt.Errorf("stack %d not found", stackID)
	}
	dep, err := a.store.GetDeployment(stackID, nodeID)
	if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
		return st, dep, fmt.Errorf("node %s is not running", nodeID)
	}
	return st, dep, nil
}

func (a *App) qrNodeIsVM(stackID int64, nodeID string) (bool, error) {
	_, dep, err := a.qrNodeDeployment(stackID, nodeID)
	if err != nil {
		return false, err
	}
	return isLimaID(dep.ContainerID), nil
}

// qrNodeScript runs a bash script on a node the way POST …/nodes/{nid}/exec runs a
// command: the engine's exec, a login shell, and a timeout enforced on the node. It
// returns stdout, or an error carrying the script's own message.
func (a *App) qrNodeScript(ctx context.Context, stackID int64, nodeID, script string, timeout time.Duration) (string, error) {
	st, dep, err := a.qrNodeDeployment(stackID, nodeID)
	if err != nil {
		return "", err
	}
	eng := a.depEngine(st, nodeID)
	ctx = withEngine(ctx, eng)
	secs := strconv.Itoa(int(timeout.Seconds()))
	cmd := []string{"/bin/sh", "-c", nodeExecWrapper, "sh", secs, "bash", "-c", script}
	res, err := eng.ExecInput(ctx, dep.ContainerID, "", cmd, nil, nil)
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		msg := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		if res.Code == 124 {
			msg = "no answer within " + timeout.String() + ": " + msg
		}
		return res.Stdout, fmt.Errorf("%s", lastLines(qrQuietSSH(msg), 600))
	}
	return res.Stdout, nil
}

var qrSSHNoise = regexp.MustCompile(`(?m)^\*\* .*\n?`)

// qrQuietSSH drops the warnings ssh prints for a VM node's exec.
func qrQuietSSH(s string) string { return strings.TrimSpace(qrSSHNoise.ReplaceAllString(s, "")) }

// ---- requirements ----

// qrNodeNeeds is what a node offers for stacks, cores and faults.
type qrNodeNeeds struct {
	VM          bool     `json:"vm"`
	Engine      string   `json:"engine"`
	GDB         bool     `json:"gdb"`
	Ptrace      bool     `json:"ptrace"`
	CoreFile    bool     `json:"coreFile"`
	CorePattern string   `json:"corePattern"`
	DataDir     string   `json:"dataDir"`
	DataMount   string   `json:"dataMount"`
	SlowDisk    string   `json:"slowDisk"` // "" none, else the state file's text
	Missing     []string `json:"missing,omitempty"`
}

const qrNeedsScript = qrServerPreamble + `
echo "gdb=$(command -v gdb >/dev/null && echo 1 || echo 0)"
echo "pid=$PID"
echo "datadir=$D"
echo "mount=$(findmnt -n -o TARGET --target "$D" 2>/dev/null)"
echo "pattern=$(cat /proc/sys/kernel/core_pattern 2>/dev/null)"
echo "ptrace_scope=$(cat /proc/sys/kernel/yama/ptrace_scope 2>/dev/null)"
echo "capeff=$(grep CapEff /proc/self/status | awk '{print $2}')"
if [ "$ENGINE" = mysql ]; then echo "corefile=$(my_print_defaults mysqld 2>/dev/null | grep -c -- '--core[-_]file')"; fi
[ -f $S/state ] && echo "slowdisk=$(tr '\n' ' ' < $S/state)"
true`

// qrCheckNode reads what a node can do for stacks, cores and faults.
func (a *App) qrCheckNode(ctx context.Context, stackID int64, nodeID, engine string) (qrNodeNeeds, error) {
	var n qrNodeNeeds
	vm, err := a.qrNodeIsVM(stackID, nodeID)
	if err != nil {
		return n, err
	}
	n.VM, n.Engine = vm, engine
	out, err := a.qrNodeScript(ctx, stackID, nodeID, "ENGINE="+engine+"\n"+qrNeedsScript, 30*time.Second)
	if err != nil {
		return n, err
	}
	kv := map[string]string{}
	for _, ln := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(ln), "="); ok {
			kv[k] = v
		}
	}
	n.GDB = kv["gdb"] == "1"
	n.DataDir, n.DataMount, n.CorePattern, n.SlowDisk = kv["datadir"], kv["mount"], kv["pattern"], kv["slowdisk"]
	n.CoreFile = engine != "mysql" || kv["corefile"] != "0"
	// CAP_SYS_PTRACE is bit 19 of the effective set; a VM node's root has every bit.
	if vm {
		n.Ptrace = kv["ptrace_scope"] != "3"
	} else if c, err := strconv.ParseUint(kv["capeff"], 16, 64); err == nil {
		n.Ptrace = c&(1<<19) != 0
	}
	if !n.GDB {
		n.Missing = append(n.Missing, "gdb is not installed on the node (it can be installed on request)")
	}
	if !n.Ptrace {
		n.Missing = append(n.Missing, "the node does not allow ptrace (a container needs SYS_PTRACE)")
	}
	if !n.CoreFile {
		n.Missing = append(n.Missing, "mysqld does not write cores: turn on keepCoreDumps (core_file) when the stack is designed")
	}
	if !vm {
		n.Missing = append(n.Missing, "a container node's core goes where the Docker host's core_pattern says, often nowhere: a VM node keeps its own")
	}
	if kv["pid"] == "" {
		n.Missing = append(n.Missing, "the server process is not running")
	}
	return n, nil
}

// ---- stacks and cores ----

// qrTakeResult is what one take gave.
type qrTakeResult struct {
	Kind    string        `json:"kind"` // stacks | gcore | abort
	Server  string        `json:"server"`
	AtMs    int64         `json:"atMs"`
	Samples int           `json:"samples,omitempty"`
	Stacks  []qrFoldStack `json:"stacks,omitempty"`
	Core    string        `json:"core,omitempty"`
	Collect bool          `json:"collect,omitempty"` // collection to the Core Dump Analyzer started
	// Where the collection puts the core, and its {core} id once an analysis client mounts that
	// directory: the run's evidence links to the core's Overview with it (coreqrlink.go).
	CoreDir  string `json:"coreDir,omitempty"`
	CoreName string `json:"coreName,omitempty"`
	CoreID   string `json:"coreId,omitempty"`
	Message  string `json:"message,omitempty"`
}

// qrFoldStack is one distinct stack and how many threads were in it.
type qrFoldStack struct {
	Count  int      `json:"count"`
	Frames []string `json:"frames"`
}

const qrGDBInstall = `if ! command -v gdb >/dev/null 2>&1; then
  if [ "$INSTALL" = 1 ]; then
    (dnf -y -q install gdb || yum -y -q install gdb || (apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq gdb)) >/dev/null 2>&1
  fi
  command -v gdb >/dev/null 2>&1 || { echo "gdb is not installed on the node"; exit 3; }
fi
`

// qrStacksScript samples every thread's stack N times.
func qrStacksScript(engine string, samples int, interval time.Duration, pids []int64, install bool) string {
	inst := "0"
	if install {
		inst = "1"
	}
	target := `T="$PID"`
	if engine == "postgres" && len(pids) > 0 {
		var ps []string
		for _, p := range pids {
			ps = append(ps, strconv.FormatInt(p, 10))
		}
		target = `T="` + strings.Join(ps, " ") + `"`
	}
	return fmt.Sprintf("ENGINE=%s\nINSTALL=%s\n%s%s%s\n"+`[ -n "$T" ] || { echo "the server process is not running"; exit 1; }
for i in $(seq %d); do
  for p in $T; do
    DEBUGINFOD_URLS= gdb -p $p -batch -iex "set debuginfod enabled off" -ex "set pagination off" -ex "thread apply all bt" 2>&1 | grep -E '^(Thread |#[0-9]+ )|ptrace'
  done
  echo "=====SAMPLE"
  [ $i -lt %d ] && sleep %s
done
true`, engine, inst, qrServerPreamble, qrGDBInstall, target, samples, samples, strconv.FormatFloat(interval.Seconds(), 'f', 3, 64))
}

var (
	qrFrameRe  = regexp.MustCompile(`^#\d+\s+(?:0x[0-9a-f]+ in )?([^\s(]+)`)
	qrThreadRe = regexp.MustCompile(`^Thread \d+`)
)

// qrFoldStacks folds gdb's "thread apply all bt" output into distinct stacks, by the
// functions in them, with how many thread-samples were in each, most common first.
func qrFoldStacks(out string) (stacks []qrFoldStack, samples int) {
	counts := map[string]int{}
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			counts[strings.Join(cur, "\x00")]++
		}
		cur = nil
	}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		switch {
		case ln == "=====SAMPLE":
			flush()
			samples++
		case qrThreadRe.MatchString(ln):
			flush()
		default:
			if m := qrFrameRe.FindStringSubmatch(ln); m != nil {
				cur = append(cur, m[1])
			}
		}
	}
	flush()
	for k, n := range counts {
		stacks = append(stacks, qrFoldStack{Count: n, Frames: strings.Split(k, "\x00")})
	}
	sort.Slice(stacks, func(i, j int) bool {
		if stacks[i].Count != stacks[j].Count {
			return stacks[i].Count > stacks[j].Count
		}
		return strings.Join(stacks[i].Frames, ",") < strings.Join(stacks[j].Frames, ",")
	})
	return stacks, samples
}

// qrGcoreScript writes a live core of the running server outside its data directory with
// DBCanvas's core writer (coretake.go; the tools arrive on stdin, so it runs through
// coreNodeScript). gcore hangs on a frozen server and can leave mysqld stopped; the writer stops
// what it can within 2 s, synthesizes the registers of the threads that will not stop, and
// always lets the server go, except a server the run itself stopped (the sigstop fault). gdb's
// gcore is used only where python3 is missing: bounded, and the server let go after it.
func qrGcoreScript(engine string, install bool) string {
	inst := "0"
	if install {
		inst = "1"
	}
	return "ENGINE=" + engine + "\nINSTALL=" + inst + "\n" + coreToolsUnpack + qrServerPreamble + `[ -n "$PID" ] || { echo "the server process is not running"; exit 1; }
mkdir -p ` + qrCoreDir + `
if command -v python3 >/dev/null 2>&1; then
  python3 "$TD/dbcanvas-corewriter.py" "$PID" ` + qrCoreDir + ` --no-cont-if-stopped | tail -1
  exit 0
fi
` + qrGDBInstall + `RSS=$(ps -o rss= -p "$PID" | tr -d ' ')
AV=$(df -Pk ` + qrCoreDir + ` | awk 'NR==2{print $4}')
[ "$AV" -gt $((RSS + 262144)) ] || { echo "not enough space in ` + qrCoreDir + `: the core needs about $((RSS/1024)) MiB, $((AV/1024)) MiB is free"; exit 1; }
WAS=$(awk '{print $3}' /proc/$PID/stat)
case "$WAS" in T|t) ;; *) trap 'kill -CONT "$PID" 2>/dev/null' EXIT ;; esac
timeout -s KILL 300 gcore -o ` + qrCoreDir + `/core "$PID" >/dev/null 2>&1 || { echo "gcore failed or took more than 5 minutes (ptrace not allowed? a thread in uninterruptible sleep?)"; exit 1; }
echo '{"ok": true, "writer": "gcore", "core": "` + qrCoreDir + `/core.'"$PID"'"}'`
}

// qrCoredumpSizeScript lets systemd-coredump keep a whole mysqld core: on Oracle Linux 9
// (systemd 252) it keeps 1 GiB and truncates the rest, and a truncated core has no shared
// library list, so gdb resolves no symbol in it. It is read at each crash; nothing restarts.
const qrCoredumpSizeScript = `case "$(cat /proc/sys/kernel/core_pattern)" in
  *systemd-coredump*)
    mkdir -p /etc/systemd/coredump.conf.d
    printf '[Coredump]\nProcessSizeMax=32G\nExternalSizeMax=32G\n' > /etc/systemd/coredump.conf.d/50-dbcanvas-qr.conf ;;
esac
`

const qrAbortScript = qrServerPreamble + qrCoredumpSizeScript + `[ -n "$PID" ] || { echo "the server process is not running"; exit 1; }
date +%s > ` + qrCoreDir + `.abort-at 2>/dev/null || true
kill -ABRT "$PID" && echo "pid=$PID"`

// qrTakeRequest is a take from the page or the evidence triggers.
type qrTakeRequest struct {
	Server     string `json:"server"` // a server key or a card id
	Kind       string `json:"kind"`   // stacks | gcore | abort
	Samples    int    `json:"samples"`
	IntervalMs int    `json:"intervalMs"`
	Install    bool   `json:"install"` // install gdb when missing
	Confirm    string `json:"confirm"` // abort: the server's name
}

func (run *qrRun) take(ref string, req qrTakeRequest) (qrTakeResult, error) {
	var c *qrCard
	for _, x := range run.cards {
		if x.target.key == ref || x.spec.ID == ref {
			c = x
			break
		}
	}
	if c == nil {
		return qrTakeResult{}, fmt.Errorf("no server %q in this run", ref)
	}
	t, err := qrFaultTargetOf(c)
	if err != nil {
		return qrTakeResult{}, err
	}
	res := qrTakeResult{Kind: req.Kind, Server: t.label}
	if !run.start.IsZero() {
		res.AtMs = time.Since(run.start).Milliseconds()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	switch req.Kind {
	case "stacks":
		n := req.Samples
		if n <= 0 {
			n = 1
		}
		if n > 20 {
			return res, fmt.Errorf("at most 20 samples")
		}
		iv := time.Duration(req.IntervalMs) * time.Millisecond
		if iv < time.Second {
			iv = time.Second // gdb pauses the server: never on a timer under a second
		}
		var pids []int64
		if t.engine == "postgres" {
			for _, x := range run.cards {
				if x.target.key == t.key {
					for _, s := range x.sessions {
						if s.serverID > 0 {
							pids = append(pids, s.serverID)
						}
					}
				}
			}
		}
		out, err := run.app.qrNodeScript(ctx, t.stackID, t.nodeID, qrStacksScript(t.engine, n, iv, pids, req.Install), time.Duration(n)*(iv+30*time.Second)+time.Minute)
		if err != nil {
			return res, err
		}
		if strings.Contains(out, "ptrace: Operation not permitted") {
			return res, fmt.Errorf("the node does not allow ptrace (a container needs SYS_PTRACE)")
		}
		res.Stacks, res.Samples = qrFoldStacks(out)
		res.Message = fmt.Sprintf("%d sample(s), %d distinct stack(s)", res.Samples, len(res.Stacks))
	case "gcore":
		out, err := run.app.coreNodeScript(ctx, t.stackID, t.nodeID, qrGcoreScript(t.engine, req.Install), 9*time.Minute)
		if err != nil {
			return res, err
		}
		w := coreLastJSON(out)
		if w["ok"] != true {
			return res, fmt.Errorf("live core: %v", w["error"])
		}
		res.Core, _ = w["core"].(string)
		res.Message = coreLiveMessage(res.Core, w)
		go run.evidenceMark(t.key, "live core taken")
		if t.engine == "mysql" && res.Core != "" {
			res.Collect = run.app.qrCollectCore(t, res.Core)
			if res.Collect {
				res.Message += "; collecting it for the Core Dump Analyzer (Diagnose, Core dump)"
			}
		}
		// The core and this run, each linked to the other (coreqrlink.go).
		link := run.qrCoreLink(t, "gcore", res.AtMs)
		link.CorePath = res.Core
		if res.Collect {
			link.CoreDir = run.app.qrCollectDir(t)
		}
		recordCoreQRLink(link)
		res.CoreDir, res.CoreName = link.CoreDir, coreQRCoreName(res.Core)
	case "abort":
		if strings.TrimSpace(req.Confirm) != t.label {
			return res, fmt.Errorf("a fatal core restarts %s and ends every session: type its name, %s, to confirm", t.label, t.label)
		}
		if t.engine != "mysql" {
			return res, fmt.Errorf("a fatal core is taken of mysqld only")
		}
		// The server's state just before it dies, as one evidence snapshot: what the
		// error log and the core will be read against.
		run.evidenceMark(t.key, "fatal core (SIGABRT) about to be taken")
		if _, err := run.app.qrNodeScript(ctx, t.stackID, t.nodeID, "ENGINE=mysql\n"+qrAbortScript, time.Minute); err != nil {
			return res, err
		}
		res.Message = "mysqld on " + t.label + " was sent SIGABRT; it prints its stack trace to the error log and restarts"
		link := run.qrCoreLink(t, "abort", res.AtMs)
		recordCoreQRLink(link)
		go run.app.qrCollectAfterAbort(t, time.Now(), &link)
	default:
		return res, fmt.Errorf("kind is stacks, gcore or abort")
	}
	run.mu.Lock()
	st := run.faults
	if st == nil {
		st = &qrFaultState{done: make(chan struct{})}
		run.faults = st
	}
	run.mu.Unlock()
	st.takeMu.Lock()
	st.takes = append(st.takes, res)
	st.takeMu.Unlock()
	// kept at once: a restart while the run goes on must not lose the take and its core's link
	run.save()
	return res, nil
}

// takesCopy is the run's takes so far.
func (run *qrRun) takesCopy() []qrTakeResult {
	run.mu.Lock()
	st := run.faults
	run.mu.Unlock()
	if st == nil {
		return nil
	}
	st.takeMu.Lock()
	defer st.takeMu.Unlock()
	return append([]qrTakeResult(nil), st.takes...)
}

// faultsAbort takes a fatal core of a server: mysqld aborts, prints its stack trace,
// writes a core when it keeps them, and is restarted by its supervisor.
func (run *qrRun) faultsAbort(serverKey, confirm string) (string, error) {
	res, err := run.take(serverKey, qrTakeRequest{Kind: "abort", Confirm: confirm})
	return res.Message, err
}

// qrCollectCore starts the Core Dump Analyzer's collection of a core on a node.
func (a *App) qrCollectCore(t qrFaultTarget, core string) bool {
	st, dep, err := a.qrNodeDeployment(t.stackID, t.nodeID)
	if err != nil {
		return false
	}
	return a.startCoreCollect(a.depEngine(st, t.nodeID), st, dep, t.nodeID, core)
}

// qrCollectDir is where the collection of a node's core puts it ("" when the node is gone).
func (a *App) qrCollectDir(t qrFaultTarget) string {
	st, dep, err := a.qrNodeDeployment(t.stackID, t.nodeID)
	if err != nil {
		return ""
	}
	return coreCollectDirOf(st, dep, t.nodeID)
}

// qrCollectAfterAbort waits for the core an abort leaves and collects it; link, when the abort
// was a run's, is recorded again with the core it left.
func (a *App) qrCollectAfterAbort(t qrFaultTarget, at time.Time, link *coreQRLink) {
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, err := a.qrNodeScript(ctx, t.stackID, t.nodeID, "ENGINE="+t.engine+"\n"+coreListScript, 50*time.Second)
		cancel()
		if err != nil {
			continue // the node may be restarting mysqld
		}
		for _, ln := range strings.Split(out, "\n") {
			f := strings.SplitN(strings.TrimSpace(ln), "\t", 3)
			if len(f) != 3 {
				continue
			}
			mt, _ := strconv.ParseFloat(f[1], 64)
			if int64(mt) >= at.Unix()-2 {
				collect := a.qrCollectCore(t, f[2])
				if link != nil {
					link.CorePath, link.Core = f[2], ""
					if collect {
						link.CoreDir = a.qrCollectDir(t)
					}
					recordCoreQRLink(*link)
				}
				return
			}
		}
	}
}

// ---- the slow data disk ----

// qrSlowDiskScript puts the server's data directory on a filesystem of its own, on a
// loop-mounted image behind a dm-delay device whose delays start at 0: the base that
// the delay, fsfreeze and dmsuspend faults act on. The original directory is kept beside
// it and put back by qrUndoSlowDiskScript.
func qrSlowDiskScript(engine string, sizeGB int) string {
	return "ENGINE=" + engine + "\nSIZE=" + strconv.Itoa(sizeGB) + "\n" + qrServerPreamble + `set -e
if [ -f $S/state ]; then echo "already prepared"; cat $S/state; exit 0; fi
[ -d "$D" ] || { echo "no data directory at $D"; exit 1; }
[ -n "$SVC" ] || { echo "no systemd unit for the server: cannot stop and start it"; exit 1; }
M=$(findmnt -n -o TARGET --target "$D")
[ "$M" != "$D" ] || { echo "$D is already a mount point"; exit 1; }
NEED=$(du -sk "$D" | awk '{print $1}')
[ $((NEED / 1048576 + 1)) -lt "$SIZE" ] || { echo "the data directory is $((NEED/1024)) MiB: a ${SIZE} GiB disk is too small"; exit 1; }
for c in losetup dmsetup mkfs.ext4 blockdev; do command -v $c >/dev/null || { echo "$c is not installed"; exit 1; }; done
modprobe dm_delay
mkdir -p $S
OWNER=$(stat -c %U:%G "$D"); MODE=$(stat -c %a "$D")
undo() {
  set +e
  echo "preparation failed; putting the data directory back"
  mountpoint -q "$D" && umount "$D"
  [ -d "$D.dbcanvas-qr-orig" ] && { rmdir "$D" 2>/dev/null; mv "$D.dbcanvas-qr-orig" "$D"; }
  umount $S/mnt 2>/dev/null
  dmsetup remove ` + qrDMName + ` 2>/dev/null
  [ -n "$LOOP" ] && losetup -d "$LOOP"
  rm -f $S/data.img $S/state
  systemctl start "$SVC"
}
trap undo ERR
truncate -s ${SIZE}G $S/data.img
LOOP=$(losetup --find --show $S/data.img)
SECT=$(blockdev --getsz "$LOOP")
echo "0 $SECT delay $LOOP 0 0 $LOOP 0 0" | dmsetup create ` + qrDMName + `
mkfs.ext4 -q -F /dev/mapper/` + qrDMName + `
systemctl stop "$SVC"
mkdir -p $S/mnt
mount /dev/mapper/` + qrDMName + ` $S/mnt
if command -v rsync >/dev/null; then rsync -aHAX "$D"/ $S/mnt/; else cp -a "$D"/. $S/mnt/; fi
umount $S/mnt
mv "$D" "$D.dbcanvas-qr-orig"
mkdir "$D"
mount /dev/mapper/` + qrDMName + ` "$D"
chown "$OWNER" "$D"; chmod "$MODE" "$D"
rm -rf "$D/lost+found"
if command -v getenforce >/dev/null && [ "$(getenforce)" != Disabled ]; then
  chcon -R --reference="$D.dbcanvas-qr-orig" "$D" 2>/dev/null || restorecon -RF "$D"
fi
` + qrCoredumpSizeScript + `PAT=$(cat /proc/sys/kernel/core_pattern)
case "$PAT" in
  /*|\|*) ;;
  *) mkdir -p /var/crash; chmod 1777 /var/crash; sysctl -q -w kernel.core_pattern=/var/crash/core.%e.%p ;;
esac
printf 'ENGINE=%s\nSVC=%s\nD=%s\nIMG=%s\nLOOP=%s\nORIG=%s\nPAT=%s\n' "$ENGINE" "$SVC" "$D" "$S/data.img" "$LOOP" "$D.dbcanvas-qr-orig" "'$PAT'" > $S/state
trap - ERR
systemctl start "$SVC"
for i in $(seq 60); do
  if [ "$ENGINE" = postgres ]; then "$PGREADY" -q && break; else mysqladmin ping >/dev/null 2>&1 && break; fi
  sleep 1
done
echo "data directory $D is now on /dev/mapper/` + qrDMName + ` (${SIZE} GiB image $S/data.img on $LOOP, delays 0 ms)"
if [ "$ENGINE" = mysql ]; then
  L=$(my_print_defaults mysqld | sed -n 's/^--log[-_]error=//p' | tail -1)
  case "$L" in "$D"/*|"") echo "warning: the error log ($L) is inside the data directory: a frozen disk stops it too";; esac
fi
echo "core files go to $(cat /proc/sys/kernel/core_pattern)"
echo "note: the disk does not survive a reboot of the node; undo before redeploying"
systemctl is-active "$SVC"`
}

// qrUndoSlowDiskScript puts the data directory back on the node's own disk, with the
// data as the slow disk holds it now.
func qrUndoSlowDiskScript() string {
	return `S=` + qrSlowDiskDir + `
[ -f $S/state ] || { echo "no slow disk is prepared on this node"; exit 0; }
. $S/state
PGREADY=$(command -v pg_isready || ls /usr/pgsql-*/bin/pg_isready /usr/lib/postgresql/*/bin/pg_isready 2>/dev/null | head -1)
set -e
dmsetup resume ` + qrDMName + ` 2>/dev/null || true
fsfreeze -u "$D" 2>/dev/null || true
pkill -f "$S/watchdog-" 2>/dev/null || true
SECT=$(blockdev --getsz "$LOOP"); echo "0 $SECT delay $LOOP 0 0 $LOOP 0 0" | dmsetup reload ` + qrDMName + ` && dmsetup resume ` + qrDMName + `
systemctl stop "$SVC"
if command -v rsync >/dev/null; then rsync -aHAX --delete "$D"/ "$ORIG"/; else rm -rf "$ORIG"/* && cp -a "$D"/. "$ORIG"/; fi
umount "$D"
rmdir "$D"
mv "$ORIG" "$D"
command -v restorecon >/dev/null && restorecon -RF "$D" 2>/dev/null || true
dmsetup remove ` + qrDMName + `
losetup -d "$LOOP"
rm -f "$IMG" $S/state
rmdir $S/mnt 2>/dev/null || true
case "$PAT" in /*|\|*) ;; *) sysctl -q -w kernel.core_pattern="$PAT";; esac
systemctl start "$SVC"
for i in $(seq 60); do
  if [ "$ENGINE" = postgres ]; then "$PGREADY" -q && break; else mysqladmin ping >/dev/null 2>&1 && break; fi
  sleep 1
done
echo "data directory $D is back on the node's own disk"
systemctl is-active "$SVC"`
}

// ---- HTTP ----

type qrNodeRequest struct {
	StackID int64  `json:"stackId"`
	NodeID  string `json:"nodeId"`
	SizeGB  int    `json:"sizeGB"`
	Confirm string `json:"confirm"`
}

// qrNodeFor resolves a request's node for the node actions: a database node, by its
// card-picker target, with its engine and label.
func (a *App) qrNodeFor(w http.ResponseWriter, r *http.Request, req *qrNodeRequest) (qrFaultTarget, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return qrFaultTarget{}, false
	}
	if err := decode(r, req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return qrFaultTarget{}, false
	}
	t, err := a.qrResolveTarget(qrCardSpec{StackID: req.StackID, NodeID: req.NodeID})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return qrFaultTarget{}, false
	}
	c := &qrCard{spec: qrCardSpec{StackID: req.StackID, NodeID: req.NodeID}, target: t}
	ft, err := qrFaultTargetOf(c)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return qrFaultTarget{}, false
	}
	return ft, true
}

// handleQueryRunNodeNeeds says what a node offers for stacks, cores and faults.
func (a *App) handleQueryRunNodeNeeds(w http.ResponseWriter, r *http.Request) {
	var req qrNodeRequest
	ft, ok := a.qrNodeFor(w, r, &req)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	n, err := a.qrCheckNode(ctx, ft.stackID, ft.nodeID, ft.engine)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, n)
}

// handleQueryRunPrepareSlowDisk puts a VM node's data directory on a delayable disk.
func (a *App) handleQueryRunPrepareSlowDisk(w http.ResponseWriter, r *http.Request) {
	var req qrNodeRequest
	ft, ok := a.qrNodeFor(w, r, &req)
	if !ok {
		return
	}
	if req.SizeGB == 0 {
		req.SizeGB = 10
	}
	if req.SizeGB < 1 || req.SizeGB > 200 {
		writeErr(w, http.StatusBadRequest, "sizeGB is between 1 and 200")
		return
	}
	if vm, err := a.qrNodeIsVM(ft.stackID, ft.nodeID); err != nil || !vm {
		writeErr(w, http.StatusBadRequest, ft.label+" is not a VM node: a container's disk is the Docker host's. Use a VM node")
		return
	}
	if strings.TrimSpace(req.Confirm) != ft.label {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("this restarts the server on %s and moves its data directory: type its name, %s, to confirm", ft.label, ft.label))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	out, err := a.qrNodeScript(ctx, ft.stackID, ft.nodeID, qrSlowDiskScript(ft.engine, req.SizeGB), 25*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": qrQuietSSH(out)})
}

// handleQueryRunUndoSlowDisk puts the data directory back on the node's own disk.
func (a *App) handleQueryRunUndoSlowDisk(w http.ResponseWriter, r *http.Request) {
	var req qrNodeRequest
	ft, ok := a.qrNodeFor(w, r, &req)
	if !ok {
		return
	}
	if strings.TrimSpace(req.Confirm) != ft.label {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("this restarts the server on %s: type its name, %s, to confirm", ft.label, ft.label))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	out, err := a.qrNodeScript(ctx, ft.stackID, ft.nodeID, qrUndoSlowDiskScript(), 25*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": qrQuietSSH(out)})
}

// handleQueryRunTake takes stacks, a live core or a fatal core of a server in a run.
func (a *App) handleQueryRunTake(w http.ResponseWriter, r *http.Request) {
	run, ok := a.qrOwnedRun(w, r)
	if !ok {
		return
	}
	var req qrTakeRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	res, err := run.take(req.Server, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleQueryRunTakes lists the takes of a run.
func (a *App) handleQueryRunTakes(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	id := r.PathValue("id")
	run := qrGet(id)
	if run == nil {
		// a run from before a restart: its saved copy keeps the takes and the faults
		v := a.qrSavedView(id)
		if v == nil {
			writeErr(w, http.StatusNotFound, "run not found")
			return
		}
		takes := append([]qrTakeResult{}, v.Takes...)
		writeJSON(w, http.StatusOK, map[string]any{"takes": a.qrTakesWithCores(id, takes), "faults": v.Faults, "saved": true})
		return
	}
	out := append([]qrTakeResult{}, run.takesCopy()...)
	writeJSON(w, http.StatusOK, map[string]any{"takes": a.qrTakesWithCores(run.id, out), "faults": run.faultsView()})
}

// qrTakesWithCores fills each core taken with where it was collected and the core it is in the
// analyzer.
func (a *App) qrTakesWithCores(runID string, out []qrTakeResult) []qrTakeResult {
	links := coreQRLinksOfRun(runID)
	for i := range out {
		if out[i].Kind != "gcore" && out[i].Kind != "abort" {
			continue
		}
		for _, l := range links {
			if l.Kind == out[i].Kind && l.AtMs == out[i].AtMs && l.Server == out[i].Server {
				if l.CoreDir != "" {
					out[i].CoreDir, out[i].CoreName = l.CoreDir, l.Core
				}
				if out[i].Core == "" {
					out[i].Core = l.CorePath
				}
			}
		}
		out[i].CoreID = a.coreIDForDir(out[i].CoreDir, out[i].CoreName)
	}
	return out
}

// faultLogBaseline finds the node's error log and counts the lines that already hold the
// fault's UntilLog text, so only a new one ends the fault.
func (run *qrRun) faultLogBaseline(af *qrAppliedFault) (string, int) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	script := `for f in /var/log/mysqld.log /var/log/mysql/error.log /var/log/mysql/mysqld.log; do [ -f "$f" ] && { echo "$f"; break; }; done`
	out, err := run.app.qrNodeScript(ctx, af.t.stackID, af.t.nodeID, script, 20*time.Second)
	path := strings.TrimSpace(out)
	if err != nil || path == "" {
		run.addNote("Fault %s on %s: no error log found to watch for %q; it is held for its full time.", af.f.Kind, af.t.label, af.f.UntilLog)
		return "", 0
	}
	return path, run.faultLogCount(af, path)
}

func (run *qrRun) faultLogCount(af *qrAppliedFault, path string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := run.app.qrNodeScript(ctx, af.t.stackID, af.t.nodeID,
		"grep -cF -- "+shellQuote(af.f.UntilLog)+" "+shellQuote(path)+" || true", 15*time.Second)
	if err != nil {
		return -1
	}
	n := 0
	fmt.Sscanf(strings.TrimSpace(out), "%d", &n)
	return n
}

// evidenceMark takes an evidence snapshot of one server of the run, marked with why, so
// a take or a fault shows on the Evidence panel's time axis. The snapshot is synchronous:
// before an abort it is the last look at the server.
func (run *qrRun) evidenceMark(serverKey, why string) {
	ev := run.evState()
	if ev == nil || ev.stopped {
		return
	}
	for _, s := range ev.servers {
		if s.key == serverKey {
			s.snapshot(why)
		}
	}
}
