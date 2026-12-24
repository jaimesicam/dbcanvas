package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// coretake.go — "Take a core now" (spec section 3, decisions D3, D10, D11).
//
// A live core is written by DBCanvas's own core writer (core_readers/_corewriter): it stops
// what it can within two seconds, synthesizes the registers of the threads that will not stop,
// and never leaves the server stopped. gdb's gcore is the second choice only, where python3 is
// missing: it fails on the arm64 container nodes and hangs on a frozen server (lab 17.1).
// Beside the core, the collector script (core_readers/_kit/dbcanvas-core-collect.sh, the same
// one customers run) puts what the core cannot hold: the error log tail, option files with
// secrets masked, grastate.dat/gvwstate.dat, /proc of the process, core_pattern.
//
// A fatal core ("abort") is offered only where the core is sure to land where it can be
// collected: on a VM node, or on a container whose core_pattern is a plain relative name and
// whose core limit is not 0 (D11). The beside files are taken before the signal, while the
// process is still there to read.

// The writer and the kit's scripts are files of the readers' tree (core_readers/_corewriter and
// core_readers/_kit), embedded once with the readers (corereaders.go's coreReadersFS).
var (
	coreWriterPy  = mustCoreFile("_corewriter/dbcanvas-corewriter.py")
	coreCollectSh = mustCoreFile("_kit/dbcanvas-core-collect.sh")
)

// mustCoreFile reads a file of the embedded core_readers tree; a missing one is a build error.
func mustCoreFile(name string) []byte {
	b, err := fs.ReadFile(coreReadersFS, "core_readers/"+name)
	if err != nil {
		panic("core_readers/" + name + " is not embedded: " + err.Error())
	}
	return b
}

func init() {
	// The analysis-client preparation stages the readers' tools (_tools/) from the same tree.
	coreToolSource = func(name string) ([]byte, error) {
		if name == "" || strings.ContainsAny(name, "/\\") || strings.HasPrefix(name, ".") {
			return nil, fmt.Errorf("bad tool name %q", name)
		}
		b, err := fs.ReadFile(coreReadersFS, "core_readers/_tools/"+name)
		if err != nil {
			return nil, fmt.Errorf("the readers' tool %s is not in this build", name)
		}
		return b, nil
	}
}

const (
	// Where taken cores go on a node: the directory the node's core listing already looks in.
	coreTakeDir = "/var/crash"
	// Where the writer and the collector are unpacked on a node.
	coreToolDir     = "/var/tmp/dbcanvas-coretools"
	coreTakeKind    = "coretake"
	coreTakeTimeout = 20 * time.Minute
	// Above this many seconds of pause a live core asks for the node's name, like a cluster member.
	coreTakeConfirmPauseS = 5.0
	// How fast the writer copies memory, for the pause estimate (lab: 1.5 GiB/s on arm64).
	coreWriterBytesPerS = 800 << 20
)

// coreKitFiles are the kit's own files (not the readers): everything under _kit/ plus the core
// writer, by the name they have at the kit's top level. buildCoreKit packs these.
func coreKitFiles() map[string][]byte {
	sub, err := fs.Sub(coreReadersFS, "core_readers")
	if err != nil {
		return nil
	}
	return coreKitFilesFrom(sub)
}

// coreKitFilesFrom reads the kit's files from a core_readers tree.
func coreKitFilesFrom(src fs.FS) map[string][]byte {
	out := map[string][]byte{}
	_ = fs.WalkDir(src, "_kit", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(p, "__pycache__") {
			return nil
		}
		if b, err := fs.ReadFile(src, p); err == nil {
			out[strings.TrimPrefix(p, "_kit/")] = b
		}
		return nil
	})
	if b, err := fs.ReadFile(src, "_corewriter/dbcanvas-corewriter.py"); err == nil {
		out["dbcanvas-corewriter.py"] = b
	}
	return out
}

// coreToolsTarball is the writer and the collector as a .tar.gz, sent on a node's stdin.
func coreToolsTarball() ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, f := range []struct {
		name string
		data []byte
	}{{"dbcanvas-corewriter.py", coreWriterPy}, {"dbcanvas-core-collect.sh", coreCollectSh}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o700, Size: int64(len(f.data)), ModTime: time.Unix(0, 0)}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(f.data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// coreTakeEngine is the core-taking engine of a node type: the server process it targets.
func coreTakeEngine(typ string) string {
	switch typ {
	case "valkey", "valkeycluster":
		return "valkey"
	}
	return engineForType(typ)
}

// coreToolsUnpack is the start of every script: the tools arrive as a tarball on stdin.
const coreToolsUnpack = `TD=` + coreToolDir + `
rm -rf "$TD"; mkdir -p "$TD" && chmod 700 "$TD" && tar -xzf - -C "$TD" || { echo "could not unpack the core tools on the node"; exit 1; }
`

// coreServerPID finds the server process; REQPID, when set, must be it or one of its children.
const coreServerPID = `case "$ENGINE" in
  mysql) PID=$(pgrep -o -x mysqld || pgrep -o -x mariadbd) ;;
  postgres) PID=$(pgrep -o -x postgres || pgrep -o -x postmaster) ;;
  mongodb) PID=$(pgrep -o -x mongod) ;;
  valkey) PID=$(pgrep -o -x valkey-server || pgrep -o -x redis-server) ;;
esac
[ -n "$PID" ] || { echo "the $ENGINE server process is not running"; exit 1; }
T=$PID
if [ -n "${REQPID:-}" ] && [ "$REQPID" != "$PID" ]; then
  [ "$(ps -o ppid= -p "$REQPID" 2>/dev/null | tr -d ' ')" = "$PID" ] || { echo "pid $REQPID is not the server or one of its processes"; exit 1; }
  T=$REQPID
fi
`

// corePGBackendPick sets T to a client backend of the postmaster PID (P-9: it was the
// checkpointer, then the logger). A client backend is told by its process title, which
// PostgreSQL sets to "postgres: [cluster: ]USER DATABASE HOST ACTIVITY", HOST being [local] or
// ADDR(PORT): that shape, not a list of auxiliary processes alone, is what picks it. Auxiliary
// processes ("postgres: logger", checkpointer, background writer, walwriter, autovacuum
// launcher/worker, archiver, walsender USER HOST(PORT) …, stats, background workers) are never
// picked; with no client backend connected the take stops and asks for a pid.
const corePGBackendPick = `B=""
  for c in $(pgrep -P "$PID"); do
    a=$(tr '\0' ' ' <"${PROCFS:-/proc}/$c/cmdline" 2>/dev/null)
    t=${a#*: }; [ "$t" != "$a" ] || continue
    case "$t" in *": "*) case "${t%%: *}" in *" "*) ;; *) t=${t#*: } ;; esac ;; esac
    case "${t%% *}" in
      logger|checkpointer|background|walwriter|autovacuum|archiver|walsender|walreceiver|walsummarizer|startup|io|stats|logical|slotsync|parallel|syslogger|bgworker:|"") continue ;;
    esac
    echo "$t" | grep -Eq '^[^ ]+ [^ ]+ (\[local\]|[^ ]+\([0-9]+\))( |$)' || continue
    B=$c; break
  done
  [ -n "$B" ] || { echo "no client backend is connected to postgres pid $PID: an abort needs one (its core holds the shared memory); give the pid of a backend"; exit 1; }
  T=$B`

// coreProbeScript prints what the take decides on, as key=value lines, and the writer's size
// estimate as the last line.
const coreProbeScript = coreToolsUnpack + coreServerPID + `
if [ "$KIND" = abort ] && [ "$ENGINE" = postgres ] && [ -z "${REQPID:-}" ]; then
  # a backend, not the postmaster: its core holds the shared memory of the whole instance, and the
  # postmaster restarts the instance instead of the server going away
  ` + corePGBackendPick + `
fi
echo "pid=$PID"
echo "target=$T"
echo "exe=$(readlink -f /proc/$T/exe)"
echo "cwd=$(readlink -f /proc/$T/cwd)"
echo "pattern=$(cat /proc/sys/kernel/core_pattern 2>/dev/null)"
echo "limit=$(awk '/^Max core file size/{print $5; exit}' /proc/$T/limits)"
echo "arch=$(uname -m)"
echo "python=$(command -v python3 >/dev/null && echo 1 || echo 0)"
echo "gcore=$(command -v gcore >/dev/null && echo 1 || echo 0)"
echo "threads=$(ls /proc/$T/task | wc -l)"
echo "dstate=$(cat /proc/$T/task/*/stat 2>/dev/null | sed 's/^.*) //' | awk '$1=="D"' | wc -l)"
echo "free=$(df -Pk ` + coreTakeDir + ` 2>/dev/null | awk 'NR==2{print $4}' || df -Pk /var | awk 'NR==2{print $4}')"
if [ "$ENGINE" = mysql ]; then echo "corefile=$(my_print_defaults mysqld 2>/dev/null | grep -c -- '--core[-_]file')"; fi
U=$(sed -n 's/.*\/\([^/]*\.service\).*/\1/p' /proc/$PID/cgroup 2>/dev/null | head -1)
echo "unit=$U"
[ -n "$U" ] && echo "restart=$(systemctl show -p Restart --value "$U" 2>/dev/null)"
if command -v python3 >/dev/null; then python3 "$TD/dbcanvas-corewriter.py" "$T" --estimate | tail -1; fi
true`

// coreLiveScript takes the live core and the beside files with the collector.
const coreLiveScript = coreToolsUnpack + coreServerPID + `mkdir -p ` + coreTakeDir + `
bash "$TD/dbcanvas-core-collect.sh" --take --yes --engine "$ENGINE" --pid "$T" --writer "$TD/dbcanvas-corewriter.py" --out ` + coreTakeDir + ` --no-bundle 2>&1 | tail -1`

// coreAbortScript collects the beside files, then sends SIGABRT.
const coreAbortScript = coreToolsUnpack + coreServerPID + qrCoredumpSizeScript + `
if [ "$ENGINE" = postgres ] && [ -z "${REQPID:-}" ]; then
  ` + corePGBackendPick + `
fi
mkdir -p ` + coreTakeDir + `
NAME=core-abort-$ENGINE-$T-$(date +%s)
bash "$TD/dbcanvas-core-collect.sh" --beside-only "$NAME" --engine "$ENGINE" --pid "$T" --out ` + coreTakeDir + ` >/dev/null 2>&1
echo "beside=` + coreTakeDir + `/$NAME.beside"
echo "cwd=$(readlink -f /proc/$T/cwd)"
echo "at=$(date +%s)"
# the take's own record: the readers name DBCanvas as the sender even when the server's crash
# handler re-raises the signal (mongod, valkey-server: the core then says "sent by itself")
printf 'by=dbcanvas\nkind=abort\npid=%s\nsender=%s\nat=%s\n' "$T" "$$" "$(date +%s)" > ` + coreTakeDir + `/$NAME.beside/taken-by.txt 2>/dev/null
kill -ABRT "$T" && { printf 'sent_ms=%s\n' "$(date +%s%3N)" >> ` + coreTakeDir + `/$NAME.beside/taken-by.txt 2>/dev/null; echo "aborted=$T"; }`

// coreAbortInfoScript writes systemd-coredump's record of the fatal core (coredumpctl info, by
// the crashed pid P) into the beside directory B, waiting a little for the journal entry.
const coreAbortInfoScript = `command -v coredumpctl >/dev/null 2>&1 || exit 0
for _ in 1 2 3 4 5; do
  if coredumpctl --no-pager info "$P" > "$B/coredumpctl.txt" 2>&1 && grep -q 'PID:' "$B/coredumpctl.txt"; then exit 0; fi
  sleep 2
done
exit 0`

// coreFindScript lists cores newer than AT where a fatal core can land: the process's working
// directory (a relative core_pattern), systemd-coredump's store, /var/crash, apport's store.
const coreFindScript = `for d in "$CWD" /var/lib/systemd/coredump /var/crash /var/lib/apport/coredump /var/lib/dbcanvas-crash; do
  [ -d "$d" ] || continue
  find "$d" -maxdepth 1 -type f \( -name 'core' -o -name 'core.*' -o -name 'core-*' -o -name 'core_*' \) -newermt "@$AT" -printf '%s\t%p\n' 2>/dev/null
done | grep -v '/core-abort-' | head -5`

// coreTakeRequest is POST /api/gdb/cores/take.
type coreTakeRequest struct {
	StackID int64  `json:"stackId"`
	NodeID  string `json:"nodeId"`
	Kind    string `json:"kind"`    // live | abort
	Confirm string `json:"confirm"` // the node's name, where asked
	PID     int    `json:"pid"`     // optional: a process of the server (a PostgreSQL backend)
	DryRun  bool   `json:"dryRun"`  // only say what would happen: size, pause, eligibility, warnings
}

var coreNodeIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// validate checks the request's shape, before anything is looked up.
func (r coreTakeRequest) validate() error {
	switch r.Kind {
	case "live", "abort":
	default:
		return fmt.Errorf("kind is live or abort")
	}
	if r.StackID <= 0 {
		return fmt.Errorf("stackId is required")
	}
	if !coreNodeIDRe.MatchString(r.NodeID) {
		return fmt.Errorf("nodeId is required (a node of the stack)")
	}
	if r.PID < 0 {
		return fmt.Errorf("pid is a process id")
	}
	return nil
}

// coreNodeFacts is what the probe found on the node.
type coreNodeFacts struct {
	VM       bool
	Engine   string
	Pattern  string // kernel.core_pattern
	Limit    string // the target's soft core limit: "unlimited" or bytes
	CoreFile bool   // mysqld has core_file on (other engines: true)
	Unit     string // the systemd unit, if any
	Restart  string // its Restart= setting
	Backend  bool   // the target is a PostgreSQL backend, not the postmaster
	Cluster  bool   // the node is a member of a cluster frame
	DState   int    // threads in uninterruptible sleep (D): they do not stop for the writer
}

// coreAbortEligible decides D11: a fatal core is offered only when the core will land where it
// can be collected. ok=false comes with the reason to show.
func coreAbortEligible(f coreNodeFacts) (bool, string) {
	p := strings.TrimSpace(f.Pattern)
	if strings.TrimSpace(f.Limit) == "0" {
		return false, "the server's core file size limit is 0 (LimitCORE / ulimit -c): the kernel would write no core"
	}
	if f.Engine == "mysql" && !f.CoreFile {
		return false, "mysqld does not write cores: turn on keepCoreDumps (core_file) when the stack is designed"
	}
	if p == "" {
		return false, "kernel.core_pattern is empty: the kernel would write no core"
	}
	if f.VM {
		if strings.HasPrefix(p, "|") && (strings.Contains(p, "/bin/false") || strings.Contains(p, "/bin/true")) {
			return false, fmt.Sprintf("kernel.core_pattern is %q: cores are thrown away on this node", p)
		}
		if strings.HasPrefix(p, "|") && strings.Contains(p, "apport") {
			return false, "kernel.core_pattern hands cores to apport, which does not keep a database server's: Wait for the next crash points it at " + coreArmCrashDir + " while the node waits"
		}
		return true, ""
	}
	// A container node: the Docker host's kernel decides (D11).
	if strings.HasPrefix(p, "|") {
		return false, fmt.Sprintf("kernel.core_pattern is %q: the Docker host's kernel pipes a crash core to a program on the host, not into this container. Use a VM node for a fatal core; a live core works here", p)
	}
	if strings.Contains(p, "/") {
		return false, fmt.Sprintf("kernel.core_pattern is %q, a path the Docker host's kernel chose: the core would land there only if this container has that directory. Use a VM node for a fatal core; a live core works here", p)
	}
	return true, ""
}

// coreTakeWarnings are what the page shows before a take.
func coreTakeWarnings(kind string, f coreNodeFacts, estBytes int64, pauseS float64) []string {
	var w []string
	if kind == "live" {
		w = append(w, fmt.Sprintf("the core will be about %s; the server is stopped while it is written, about %.1f s", humanBytes(float64(estBytes)), pauseS))
		if f.DState > 0 {
			// B12: promised 1.1 s, paused 4.0 s with 12 threads synthesized on frozen storage
			w = append(w, fmt.Sprintf("%d thread(s) are in uninterruptible sleep (D, usually waiting on storage): they do not stop, so the pause runs to the writer's stop limit and their registers are synthesized from /proc", f.DState))
		}
		if f.Cluster {
			switch f.Engine {
			case "mysql":
				w = append(w, "a Galera member paused longer than evs.inactive_timeout (15 s by default) is evicted; a replica lags for the pause")
			case "mongodb":
				w = append(w, "a primary paused longer than electionTimeoutMillis (10 s by default) loses its primary role")
			case "valkey":
				w = append(w, "a cluster node paused longer than cluster-node-timeout is failed over")
			default:
				w = append(w, "the other members see this one stop answering for the pause")
			}
		}
		return w
	}
	if f.Engine == "postgres" {
		w = append(w, "aborting a PostgreSQL backend makes the postmaster end every session and restart the instance (crash recovery); the backend's core holds the shared memory of the whole instance")
	} else {
		w = append(w, "the server dies with SIGABRT: every session ends, and it comes back only if its supervisor restarts it")
	}
	if f.Unit != "" && !f.Backend {
		switch f.Restart {
		case "", "no":
			w = append(w, fmt.Sprintf("systemd unit %s has Restart=no: the server stays down, and the unit failed, until it is started again (systemctl start %s)", f.Unit, f.Unit))
		default:
			w = append(w, fmt.Sprintf("systemd unit %s has Restart=%s: it is restarted, unless the unit hits its start limit, in which case it is left failed (systemctl reset-failed %s; systemctl start %s)", f.Unit, f.Restart, f.Unit, f.Unit))
		}
	}
	if strings.Contains(f.Pattern, "systemd-coredump") {
		w = append(w, "systemd-coredump keeps the core compressed under /var/lib/systemd/coredump; its size limit is raised for it")
	}
	if f.Cluster {
		w = append(w, coreClusterRejoinWarning(f.Engine))
	}
	return w
}

// coreTakeNeedsConfirm says whether a take asks for the node's name typed.
func coreTakeNeedsConfirm(kind string, f coreNodeFacts, pauseS float64) bool {
	return kind == "abort" || f.Cluster || pauseS > coreTakeConfirmPauseS
}

// coreTakePlan is the answer to a dry run, and the first part of every answer.
type coreTakePlan struct {
	Kind          string   `json:"kind"`
	Node          string   `json:"node"`
	Engine        string   `json:"engine"`
	VM            bool     `json:"vm"`
	PID           int      `json:"pid"`    // the server
	Target        int      `json:"target"` // the process the core is of
	Exe           string   `json:"exe"`
	Arch          string   `json:"arch"`
	Threads       int      `json:"threads"`
	EstimateBytes int64    `json:"estimateBytes"`
	PauseS        float64  `json:"pauseS"`
	FreeBytes     int64    `json:"freeBytes"`
	CoreDir       string   `json:"coreDir"`
	CorePattern   string   `json:"corePattern"`
	CoreLimit     string   `json:"coreLimit"`
	Writer        string   `json:"writer"` // corewriter | gcore | none
	AbortOK       bool     `json:"abortOk"`
	AbortReason   string   `json:"abortReason,omitempty"`
	NeedsConfirm  bool     `json:"needsConfirm"`
	Warnings      []string `json:"warnings"`
	Problems      []string `json:"problems,omitempty"` // what stops this take
}

// coreParseProbe turns the probe's output into facts and a plan.
func coreParseProbe(out string) (map[string]string, map[string]any) {
	kv := map[string]string{}
	var est map[string]any
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "{") {
			_ = json.Unmarshal([]byte(ln), &est)
			continue
		}
		if k, v, ok := strings.Cut(ln, "="); ok {
			kv[k] = v
		}
	}
	return kv, est
}

func (a *App) coreNodeScript(ctx context.Context, stackID int64, nodeID, script string, timeout time.Duration) (string, error) {
	st, dep, err := a.qrNodeDeployment(stackID, nodeID)
	if err != nil {
		return "", err
	}
	tools, err := coreToolsTarball()
	if err != nil {
		return "", err
	}
	eng := a.depEngine(st, nodeID)
	ctx = withEngine(ctx, eng)
	cmd := []string{"/bin/sh", "-c", nodeExecWrapper, "sh", strconv.Itoa(int(timeout.Seconds())), "bash", "-c", script}
	res, err := eng.ExecInput(ctx, dep.ContainerID, "", cmd, nil, tools)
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

func coreScriptEnv(engine, kind string, pid int) string {
	s := "ENGINE=" + engine + "\nKIND=" + kind + "\n"
	if pid > 0 {
		s += "REQPID=" + strconv.Itoa(pid) + "\n"
	}
	return s
}

// handleCoreTake is POST /api/gdb/cores/take.
func (a *App) handleCoreTake(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req coreTakeRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := req.validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := a.store.GetStack(req.StackID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "stack not found")
		return
	}
	var node designNode
	for _, n := range buildDoc(st).Nodes {
		if n.ID == req.NodeID {
			node = n
		}
	}
	if node.ID == "" {
		writeErr(w, http.StatusNotFound, "no node "+req.NodeID+" in this stack")
		return
	}
	engine := coreTakeEngine(node.Type)
	if engine == "" {
		writeErr(w, http.StatusBadRequest, "a core is taken of a database server: "+req.NodeID+" is a "+node.Type+" node")
		return
	}
	_, dep, err := a.qrNodeDeployment(req.StackID, req.NodeID)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	label := node.Label
	if label == "" {
		label = node.ID
	}
	ctx, cancel := context.WithTimeout(context.Background(), coreTakeTimeout+time.Minute)
	defer cancel()
	out, err := a.coreNodeScript(ctx, req.StackID, req.NodeID, coreScriptEnv(engine, req.Kind, req.PID)+coreProbeScript, time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "look at the node: "+err.Error())
		return
	}
	kv, est := coreParseProbe(out)
	facts := coreNodeFacts{VM: isLimaID(dep.ContainerID), Engine: engine, Pattern: kv["pattern"], Limit: kv["limit"],
		CoreFile: engine != "mysql" || kv["corefile"] != "0", Unit: kv["unit"], Restart: kv["restart"],
		Backend: kv["target"] != kv["pid"], Cluster: node.FrameID != ""}
	facts.DState, _ = strconv.Atoi(strings.TrimSpace(kv["dstate"]))
	coreRememberFacts(req.StackID, req.NodeID, facts)
	plan := coreTakePlan{Kind: req.Kind, Node: label, Engine: engine, VM: facts.VM, Exe: kv["exe"], Arch: kv["arch"],
		CoreDir: coreTakeDir, CorePattern: facts.Pattern, CoreLimit: facts.Limit, Writer: "corewriter"}
	plan.PID, _ = strconv.Atoi(kv["pid"])
	plan.Target, _ = strconv.Atoi(kv["target"])
	plan.Threads, _ = strconv.Atoi(kv["threads"])
	if kb, err := strconv.ParseInt(kv["free"], 10, 64); err == nil {
		plan.FreeBytes = kb << 10
	}
	if v, ok := est["estimate_bytes"].(float64); ok {
		plan.EstimateBytes = int64(v)
	}
	plan.PauseS = float64(int(float64(plan.EstimateBytes)/coreWriterBytesPerS*10+5)) / 10
	switch {
	case kv["python"] == "1":
	case kv["gcore"] == "1":
		plan.Writer = "gcore"
		plan.Warnings = append(plan.Warnings, "python3 is not on the node: gdb's gcore is used, which waits for every thread to stop (bounded to 5 minutes, the server is let go after)")
	default:
		plan.Writer = "none"
		if req.Kind == "live" {
			plan.Problems = append(plan.Problems, "neither python3 (for the core writer) nor gdb (gcore) is on the node")
		}
	}
	if req.Kind == "live" && plan.EstimateBytes > 0 && plan.FreeBytes > 0 && plan.FreeBytes < plan.EstimateBytes+(256<<20) {
		plan.Problems = append(plan.Problems, fmt.Sprintf("not enough space in %s: the core needs about %s, %s is free", coreTakeDir, humanBytes(float64(plan.EstimateBytes)), humanBytes(float64(plan.FreeBytes))))
	}
	plan.AbortOK, plan.AbortReason = coreAbortEligible(facts)
	plan.NeedsConfirm = coreTakeNeedsConfirm(req.Kind, facts, plan.PauseS)
	plan.Warnings = append(plan.Warnings, coreTakeWarnings(req.Kind, facts, plan.EstimateBytes, plan.PauseS)...)
	if req.DryRun {
		writeJSON(w, http.StatusOK, plan)
		return
	}
	if req.Kind == "abort" && !plan.AbortOK {
		writeJSON(w, http.StatusConflict, map[string]any{"error": plan.AbortReason, "plan": plan})
		return
	}
	if len(plan.Problems) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": strings.Join(plan.Problems, "; "), "plan": plan})
		return
	}
	if plan.NeedsConfirm && strings.TrimSpace(req.Confirm) != label {
		why := "type the node's name, " + label + ", to confirm"
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": why + ": " + strings.Join(plan.Warnings, "; "), "plan": plan})
		return
	}
	key := captureKey(req.StackID, req.NodeID, coreTakeKind)
	if v, loaded := a.captures.Load(key); loaded && v.(*captureState).Status == captureRunning {
		writeErr(w, http.StatusConflict, "a core is already being taken of "+label)
		return
	}
	state := &captureState{Status: captureRunning, Started: time.Now().UTC().Format(time.RFC3339)}
	a.captures.Store(key, state)
	if req.Kind == "live" {
		out, err := a.coreNodeScript(ctx, req.StackID, req.NodeID, coreScriptEnv(engine, req.Kind, plan.Target)+coreLiveScript, coreTakeTimeout)
		res := coreLastJSON(out)
		state.Finished = time.Now().UTC().Format(time.RFC3339)
		if err == nil && res["ok"] != true {
			err = fmt.Errorf("%v", res["error"])
		}
		if err != nil {
			state.Status, state.Message = "error", err.Error()
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "take a live core: " + err.Error(), "plan": plan})
			return
		}
		core, _ := res["core"].(string)
		state.Status, state.Message, state.Name = captureDone, "live core written to "+core, core
		msg := coreLiveMessage(core, res["writer"])
		// The core goes on to the analyzer's directory, with the server binary, its libraries and
		// the files beside it, as the Query Runner's do (gdbcollect.go); an analysis client that
		// mounts it lists it.
		collecting := coreSafePath.MatchString(core) &&
			a.qrCollectCore(qrFaultTarget{stackID: req.StackID, nodeID: req.NodeID, engine: engine}, core)
		if collecting {
			msg += "; it is being collected for an analysis client (Diagnose, Core dump, the node's cores)"
		}
		writeJSON(w, http.StatusOK, map[string]any{"plan": plan, "core": core, "beside": res["beside"], "writer": res["writer"],
			"collecting": collecting, "message": msg})
		return
	}
	out, err = a.coreNodeScript(ctx, req.StackID, req.NodeID, coreScriptEnv(engine, req.Kind, req.PID)+coreAbortScript, 2*time.Minute)
	akv, _ := coreParseProbe(out)
	if err != nil || akv["aborted"] == "" {
		msg := "the signal was not sent"
		if err != nil {
			msg = err.Error()
		}
		state.Status, state.Message = "error", msg
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "abort: " + msg, "plan": plan})
		return
	}
	state.Message = "SIGABRT sent to pid " + akv["aborted"] + "; waiting for its core"
	go a.coreWaitAfterAbort(req.StackID, req.NodeID, state, akv["cwd"], akv["at"], akv["beside"])
	writeJSON(w, http.StatusAccepted, map[string]any{"plan": plan, "beside": akv["beside"], "aborted": akv["aborted"],
		"message": state.Message + " (cores land in " + coreAbortWhere(facts, akv["cwd"]) + ")"})
}

// coreAbortWhere says where a fatal core lands, for the message.
func coreAbortWhere(f coreNodeFacts, cwd string) string {
	p := strings.TrimSpace(f.Pattern)
	switch {
	case strings.Contains(p, "systemd-coredump"):
		return "/var/lib/systemd/coredump (systemd-coredump)"
	case strings.HasPrefix(p, "|"):
		return "where " + strings.Fields(strings.TrimPrefix(p, "|"))[0] + " puts them"
	case strings.HasPrefix(p, "/"):
		return p[:strings.LastIndex(p, "/")+1]
	default:
		return cwd + "/" + p
	}
}

func coreLiveMessage(core string, writer any) string {
	m := "live core written to " + core + "; the server kept running"
	if w, ok := writer.(map[string]any); ok {
		if p, ok := w["paused_s"].(float64); ok {
			m += fmt.Sprintf(" (stopped %.2f s", p)
			if s, ok := w["synthesized"].([]any); ok && len(s) > 0 {
				m += fmt.Sprintf("; %d thread(s) would not stop: their registers were read from /proc", len(s))
			}
			m += ")"
		}
	}
	return m
}

// coreLastJSON is the last JSON object line of a script's output.
func coreLastJSON(out string) map[string]any {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var m map[string]any
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), &m) == nil {
			return m
		}
	}
	return map[string]any{"ok": false, "error": "no answer from the collector: " + lastLines(out, 300)}
}

// coreWaitAfterAbort waits for the fatal core and records where it is, beside the files taken
// before the signal.
func (a *App) coreWaitAfterAbort(stackID int64, nodeID string, state *captureState, cwd, at, beside string) {
	if _, err := strconv.ParseInt(at, 10, 64); err != nil || !coreSafePath.MatchString(beside) {
		state.Status, state.Message = "error", "no abort time from the node"
		return
	}
	if !coreSafePath.MatchString(cwd) {
		cwd = "/nonexistent"
	}
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, err := a.qrNodeScript(ctx, stackID, nodeID, "CWD='"+cwd+"'\nAT="+at+"\n"+coreFindScript, 50*time.Second)
		cancel()
		if err != nil {
			continue // the node may be restarting the server
		}
		for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
			f := strings.SplitN(ln, "\t", 2)
			if len(f) != 2 || !coreSafePath.MatchString(f[1]) {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			_, _ = a.qrNodeScript(ctx, stackID, nodeID, "printf '%s\\n' '"+f[1]+"' > '"+beside+"/core.txt'", 30*time.Second)
			cancel()
			// systemd-coredump's record of this core: the beside files were taken before the
			// signal, when it had none (PXC re-test 4: coredumpctl.txt was empty).
			if m := coreSDCName.FindStringSubmatch(path.Base(f[1])); m != nil {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				_, _ = a.qrNodeScript(ctx, stackID, nodeID, "B='"+beside+"'\nP="+m[1]+"\n"+coreAbortInfoScript, 50*time.Second)
				cancel()
			}
			state.Status, state.Name = captureDone, f[1]
			state.Message = "fatal core written to " + f[1] + "; collected beside it: " + beside
			if st, _, err := a.qrNodeDeployment(stackID, nodeID); err == nil && coreTakeEngine(nodeTypeIn(st, nodeID)) != "" &&
				a.qrCollectCore(qrFaultTarget{stackID: stackID, nodeID: nodeID, engine: coreTakeEngine(nodeTypeIn(st, nodeID))}, f[1]) {
				state.Message += "; it is being collected for an analysis client"
			}
			state.Finished = time.Now().UTC().Format(time.RFC3339)
			return
		}
	}
	state.Status = "error"
	state.Message = "no core appeared within 5 minutes of the abort (core_pattern, the core limit, or the server's own handler)"
	state.Finished = time.Now().UTC().Format(time.RFC3339)
}

// coreClusterRejoinWarning: what happens to a cluster member that dies, in its engine's words.
func coreClusterRejoinWarning(engine string) string {
	switch engine {
	case "mysql", "galera":
		return "a cluster member that dies leaves the cluster and rejoins when it is back (by IST, or SST when gcache no longer covers the gap)"
	case "mongodb":
		return "a replica set member that dies leaves the set and catches up from the oplog when it is back (initial sync if it fell off the oplog)"
	case "postgres":
		return "a primary that dies stops its standbys' streaming until it is back (they wait and reconnect); a standby that dies catches up from the primary's WAL"
	case "valkey":
		return "a node that dies is failed over in a cluster, and a replica resynchronises (partial or full) when it is back"
	}
	return "a cluster member that dies leaves the cluster and rejoins when it is back"
}
