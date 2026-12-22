package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// corearm.go — "Wait for the next crash" (spec section 3, the third way of Take a core; D3, D11).
//
// Arming a node makes sure the server's next crash leaves a core that can be collected, and a
// watcher collects it when it does:
//
//   - the running server's core size limit is raised (prlimit, python3's resource.prlimit where
//     util-linux is missing), for the server and its processes (PostgreSQL's backends);
//   - its systemd unit gets LimitCORE=infinity in a drop-in, which applies when the unit next
//     starts (the page says so);
//   - on a VM node, kernel.core_pattern is checked: systemd-coredump gets a drop-in raising
//     ProcessSizeMax and ExternalSizeMax (its 2G default cuts a large server's core); a pattern
//     that throws cores away (|/bin/false, empty) or hands them to apport is pointed at
//     /var/lib/dbcanvas-crash for as long as the node is armed;
//   - mysqld writes a core only with core-file, read at start: a drop-in in the option
//     directory turns it on from mysqld's next start (keepCoreDumps does the same at deploy);
//   - on a container node nothing of the host is changed: the node is armed only when the core
//     would land inside the container (core_pattern a plain file name), as for an abort (D11).
//
// What was there before is kept on the node (/var/lib/dbcanvas-corearm/state), so disarming puts
// it back even after DBCanvas restarted. The watcher polls each armed node every 30 s with one
// cheap script (find, no gdb); a core newer than the arm, of the server, not one DBCanvas took
// itself, and not written to for 40 s, is caught: the beside files are taken with the collector
// (the error log tail holds the crash's stack trace), the core is collected the usual way
// (startCoreCollect), it is recorded as a crash core (coreqrlink.go, source "crash") so the
// Cores list says how:"crash", and the bell says so.

const (
	coreArmPollEvery = 30 * time.Second
	// A core not written to for this long is complete (the kernel writes a large one for a
	// while), and a take's own abort waiter (every 10 s) has had its turn.
	coreArmSettleS = 40
	// coreArmCrashDir is where a VM's core_pattern is pointed while armed, when it threw cores away.
	coreArmCrashDir = "/var/lib/dbcanvas-crash"
	// coreArmStateDir keeps on the node what arming changed, for disarm.
	coreArmStateDir = "/var/lib/dbcanvas-corearm"
	// After a restart with no core, this many polls pass before the bell says so.
	coreArmNoCorePolls = 3
)

// coreArmRaiseFn raises the core limit of pid $1 (soft and hard to unlimited, else soft to the
// hard limit), with prlimit, else python3. Shared by the arm and the poll.
const coreArmRaiseFn = `lim() { awk '/^Max core file size/{print $5 ":" $6; exit}' "$P/$1/limits" 2>/dev/null; }
raise() {
  h=$(lim "$1"); h=${h#*:}
  if command -v prlimit >/dev/null 2>&1; then
    prlimit --pid "$1" --core=unlimited:unlimited 2>/dev/null || prlimit --pid "$1" --core="$h:$h" 2>/dev/null
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$1" 2>/dev/null <<'PY'
import resource, sys
p = int(sys.argv[1])
s, h = resource.prlimit(p, resource.RLIMIT_CORE)
try:
    resource.prlimit(p, resource.RLIMIT_CORE, (resource.RLIM_INFINITY, resource.RLIM_INFINITY))
except (OSError, ValueError):
    resource.prlimit(p, resource.RLIMIT_CORE, (h, h))
PY
  fi
}
raiseall() { pgrep -P "$1" 2>/dev/null | while read -r c; do raise "$c"; done; raise "$1"; }
`

// coreArmScript arms the node: env ENGINE, VM (1 on a VM node); ROOT and PROCFS for the tests.
// It prints key=value lines: refuse= (nothing was changed), pattern, limit_before, limit,
// unit, corefile, change= / pending= / warn= (each in words), pattern_now, armed=1.
const coreArmScript = `R=${ROOT:-}; P=${PROCFS:-/proc}
` + coreServerPID + coreArmRaiseFn + `PAT=$(cat "$P/sys/kernel/core_pattern" 2>/dev/null)
echo "pattern=$PAT"
if [ "${VM:-0}" != 1 ]; then
  case "$PAT" in
    "") echo "refuse=kernel.core_pattern is empty: the kernel would write no core. Use a VM node to wait for a crash core"; exit 0 ;;
    "|"*) echo "refuse=kernel.core_pattern is $PAT: the Docker host's kernel pipes a crash core to a program on the host, not into this container. Use a VM node to wait for a crash core; a live core works here"; exit 0 ;;
    */*) echo "refuse=kernel.core_pattern is $PAT, a path the Docker host's kernel chose: the core would land there only if this container has that directory. Use a VM node to wait for a crash core; a live core works here"; exit 0 ;;
  esac
fi
S="$R` + coreArmStateDir + `"
mkdir -p "$S" && touch "$S/state" || { echo "cannot write $S on the node"; exit 1; }
save() { grep -q "^$1=" "$S/state" 2>/dev/null || printf '%s=%s\n' "$1" "$2" >> "$S/state"; }
OLD=$(lim "$PID")
save pid "$PID"
save limit "$OLD"
raiseall "$PID"
NEW=$(lim "$PID")
echo "limit_before=$OLD"
echo "limit=$NEW"
if [ "$OLD" != "$NEW" ]; then echo "change=the core size limit of the running server (pid $PID and its processes) is raised from ${OLD%%:*} to ${NEW%%:*}"; fi
U=$(sed -n 's/.*\/\([^/]*\.service\).*/\1/p' "$P/$PID/cgroup" 2>/dev/null | head -1)
echo "unit=$U"
if [ -n "$U" ] && command -v systemctl >/dev/null 2>&1; then
  if [ "$(systemctl show -p LimitCORE --value "$U" 2>/dev/null)" != infinity ]; then
    D="$R/etc/systemd/system/$U.d"
    if mkdir -p "$D" && printf '# written by DBCanvas (wait for the next crash); removed when the node is disarmed\n[Service]\nLimitCORE=infinity\n' > "$D/dbcanvas-core.conf"; then
      save unit_dropin "$D/dbcanvas-core.conf"
      systemctl daemon-reload >/dev/null 2>&1
      echo "pending=$U gets LimitCORE=infinity ($D/dbcanvas-core.conf): it applies when the unit next starts, so a restarted server keeps the raised limit"
    fi
  fi
fi
if [ "${VM:-0}" = 1 ]; then
  case "$PAT" in
    *systemd-coredump*)
      CD="$R/etc/systemd/coredump.conf.d"
      if mkdir -p "$CD" && printf '# written by DBCanvas (wait for the next crash); removed when the node is disarmed\n[Coredump]\nStorage=external\nProcessSizeMax=32G\nExternalSizeMax=32G\n' > "$CD/dbcanvas-core.conf"; then
        save coredump_dropin "$CD/dbcanvas-core.conf"
        echo "change=systemd-coredump keeps cores up to 32G ($CD/dbcanvas-core.conf: ProcessSizeMax, ExternalSizeMax; its 2G default cuts a large server's core)"
      fi ;;
    ""|"|/bin/false"*|"|/bin/true"*|"|/usr/bin/false"*|"|/usr/bin/true"*|*apport*)
      mkdir -p "$R` + coreArmCrashDir + `" && chmod 1777 "$R` + coreArmCrashDir + `"
      save core_pattern "$PAT"
      if printf '%s\n' "` + coreArmCrashDir + `/core.%e.%p.%t" > "$P/sys/kernel/core_pattern"; then
        echo "change=kernel.core_pattern is ` + coreArmCrashDir + `/core.%e.%p.%t while the node is armed (it was ${PAT:-empty}, which keeps no core)"
      fi ;;
  esac
fi
if [ "$ENGINE" = mysql ]; then
  CF=0
  if my_print_defaults mysqld 2>/dev/null | grep -q -- '--core[-_]file'; then CF=1; fi
  MINE=$(sed -n 's/^mycnf=//p;s/^mycnf_line=//p' "$S/state" | head -1)
  if [ -n "$MINE" ] && [ "$MINE" -nt "$P/$PID" ]; then CF=0; fi
  if tr '\0' '\n' < "$P/$PID/cmdline" 2>/dev/null | grep -q -- '--core[-_]file'; then CF=1; fi
  echo "corefile=$CF"
  if [ "$CF" = 0 ]; then
    INC=""
    for f in "$R/etc/my.cnf" "$R/etc/mysql/my.cnf"; do
      [ -f "$f" ] || continue
      INC=$(sed -n 's/^!includedir[[:space:]]*//p' "$f" | head -1)
      [ -n "$INC" ] && break
    done
    INC=${INC%/}
    if [ -n "$INC" ] && [ -d "$R$INC" ] && printf '# written by DBCanvas (wait for the next crash); removed when the node is disarmed\n[mysqld]\ncore-file\n' > "$R$INC/zz-dbcanvas-core.cnf"; then
      save mycnf "$R$INC/zz-dbcanvas-core.cnf"
      echo "pending=mysqld writes a core only with core-file, which it reads at start: $INC/zz-dbcanvas-core.cnf turns it on when mysqld next restarts. Until then a crash leaves its stack trace in the error log and no core"
    else
      # No option directory (PXC's my.cnf has no !includedir): a marked line under [mysqld] in my.cnf
      # itself, which disarm takes out again (the marker line and the line after it).
      MF=""
      for f in "$R/etc/my.cnf" "$R/etc/mysql/my.cnf"; do
        [ -f "$f" ] && grep -q '^\[mysqld\]' "$f" && { MF=$f; break; }
      done
      if [ -n "$MF" ] && grep -qxF "` + coreArmMyCnfMark + `" "$MF"; then
        save mycnf_line "$MF"
        echo "pending=mysqld writes a core only with core-file, which it reads at start: the marked core-file line under [mysqld] in ${MF#$R} turns it on when mysqld next restarts. Until then a crash leaves its stack trace in the error log and no core"
      elif [ -n "$MF" ] && awk -v m="` + coreArmMyCnfMark + `" '{print} !d && /^\[mysqld\]/{print m; print "core-file"; d=1}' "$MF" > "$MF.dbcanvas-tmp" && cat "$MF.dbcanvas-tmp" > "$MF"; then
        rm -f "$MF.dbcanvas-tmp"
        save mycnf_line "$MF"
        echo "pending=mysqld writes a core only with core-file, which it reads at start: a marked core-file line under [mysqld] in ${MF#$R} turns it on when mysqld next restarts. Until then a crash leaves its stack trace in the error log and no core"
      else
        rm -f "$MF.dbcanvas-tmp" 2>/dev/null
        echo "warn=mysqld runs without core-file and no option file with [mysqld] was found to add it to: turn on keepCoreDumps for the node, or add core-file under [mysqld]"
      fi
    fi
  fi
fi
echo "pattern_now=$(cat "$P/sys/kernel/core_pattern" 2>/dev/null)"
echo "armed=1"`

// coreArmPollScript is the watcher's look at an armed node: env ENGINE, SINCE (epoch seconds);
// ROOT and PROCFS for the tests. It prints pid=, limit=, reraised=1 when a restarted server's
// limit was raised again, now=, then one "core<TAB>bytes<TAB>mtime<TAB>path" line per core of the
// server newer than SINCE that DBCanvas did not take itself.
// coreArmMyCnfMark marks the core-file line arming adds to my.cnf when there is no option directory.
const coreArmMyCnfMark = "# added by DBCanvas (wait for the next crash); removed when the node is disarmed"

const coreArmPollScript = `R=${ROOT:-}; P=${PROCFS:-/proc}
` + coreEngineNames + coreArmRaiseFn + `PID=""
for n in $NAMES; do p=$(pgrep -o -x "$n" 2>/dev/null) && PID=$p && break; done
echo "pid=$PID"
if [ -n "$PID" ]; then
  L=$(lim "$PID")
  if [ "${L%%:*}" != unlimited ]; then raiseall "$PID"; echo "reraised=1"; fi
  echo "limit=$(lim "$PID")"
  if [ "${ENGINE:-mysql}" = mysql ]; then
    # core-file as the running mysqld read it: an option file DBCanvas wrote after it started does not count yet
    CF=0
    if my_print_defaults mysqld 2>/dev/null | grep -q -- '--core[-_]file'; then CF=1; fi
    MINE=$(sed -n 's/^mycnf=//p;s/^mycnf_line=//p' "$R` + coreArmStateDir + `/state" 2>/dev/null | head -1)
    if [ -n "$MINE" ] && [ "$MINE" -nt "$P/$PID" ]; then CF=0; fi
    if tr '\0' '\n' < "$P/$PID/cmdline" 2>/dev/null | grep -q -- '--core[-_]file'; then CF=1; fi
    echo "corefile=$CF"
  fi
fi
echo "now=$(date +%s)"
# How the unit's last run ended: a stop or restart someone asked for leaves no core, and is no warning.
if [ -n "${UNIT:-}" ] && command -v journalctl >/dev/null 2>&1; then
  J=$(journalctl -u "$UNIT" --since "@$SINCE" -o cat --no-pager 2>/dev/null | grep -E 'Main process exited|Failed with result|Stopping|Deactivated successfully|Stopped' | tail -3)
  case "$J" in
    *code=killed*|*code=dumped*|*"Failed with result"*) echo "lastexit=abnormal" ;;
    *Stopping*|*"Deactivated successfully"*|*Stopped*|*status=0/SUCCESS*) echo "lastexit=clean" ;;
  esac
fi
case "${ENGINE:-mysql}" in
  postgres) D="$R/var/lib/pgsql/*/data $R/var/lib/postgresql/*/main $R/var/lib/pgsql/data" ;;
  mongodb) D="$R/var/lib/mongo $R/var/lib/mongodb" ;;
  valkey) D="$R/var/lib/valkey $R/var/lib/redis" ;;
  *) D="$R/var/lib/mysql $R$(my_print_defaults mysqld 2>/dev/null | sed -n 's/^--datadir=//p' | tail -1)" ;;
esac
if [ -n "$PID" ]; then D="$D $(readlink -f "$P/$PID/cwd" 2>/dev/null)"; fi
taken() {
  [ -e "$1.beside/writer.json" ] && return 0
  grep -qxF -- "$1" "$R"/var/crash/*.beside/core.txt 2>/dev/null && return 0
  for t in "$R"/var/crash/*.beside/taken-by.txt; do
    [ -f "$t" ] || continue
    a=$(sed -n 's/^at=//p' "$t" | head -1)
    [ -n "$a" ] && [ "$2" -ge "$a" ] && [ "$2" -le $((a + 300)) ] && return 0
  done
  return 1
}
TAB=$(printf '\t')
for d in $D "$R/var/lib/systemd/coredump" "$R/var/lib/apport/coredump" "$R/var/crash" "$R` + coreArmCrashDir + `"; do
  [ -d "$d" ] || continue
  find "$d" -maxdepth 1 -type f \( -name core -o -name 'core.*' -o -name 'core-*' -o -name 'core_*' \) -size +100k -newermt "@$SINCE" -printf '%s\t%T@\t%p\n' 2>/dev/null
done | sort -u -t "$TAB" -k3,3 | while IFS="$TAB" read -r sz mt f; do
  mt=${mt%.*}
  case "$f" in
    "$R/var/lib/systemd/coredump/"*|"$R/var/lib/apport/coredump/"*|"$R/var/crash/"*|"$R` + coreArmCrashDir + `/"*)
      ok=0; b=${f##*/}
      for n in $NAMES; do case "$b" in *"$n"*) ok=1 ;; esac; done
      [ "$ok" = 1 ] || continue ;;
  esac
  taken "$f" "$mt" && continue
  printf 'core\t%s\t%s\t%s\n' "$sz" "$mt" "$f"
done
true`

// coreArmCatchScript takes the beside files of a caught crash core (env ENGINE, CORE): the server
// that crashed is gone, so no /proc of it (--pid 0); the error log tail, option files, Galera's
// state files, dmesg and the journal are what it left. core.txt names the core, so the collection
// (coreStageScript) packs them with it; caught-by.txt says the watcher caught it.
const coreArmCatchScript = coreToolsUnpack + `mkdir -p ` + coreTakeDir + `
NAME=core-crash-$ENGINE-$(date +%s)
bash "$TD/dbcanvas-core-collect.sh" --beside-only "$NAME" --engine "$ENGINE" --pid 0 --out ` + coreTakeDir + ` >/dev/null 2>&1
B=` + coreTakeDir + `/$NAME.beside
mkdir -p "$B"
printf '%s\n' "$CORE" > "$B/core.txt"
printf 'by=dbcanvas-watch\nkind=crash\nat=%s\n' "$(date +%s)" > "$B/caught-by.txt"
echo "beside=$B"
`

// coreDisarmScript puts back what coreArmScript changed, from the node's own record.
const coreDisarmScript = `R=${ROOT:-}; P=${PROCFS:-/proc}
S="$R` + coreArmStateDir + `"
[ -f "$S/state" ] || { echo "note=nothing to put back on this node (no record of an arm)"; echo "disarmed=1"; exit 0; }
get() { sed -n "s/^$1=//p" "$S/state" | head -1; }
setlim() {
  if command -v prlimit >/dev/null 2>&1; then prlimit --pid "$1" --core="$2" 2>/dev/null
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$1" "$2" 2>/dev/null <<'PY'
import resource, sys
v = [resource.RLIM_INFINITY if x == "unlimited" else int(x) for x in sys.argv[2].split(":")]
resource.prlimit(int(sys.argv[1]), resource.RLIMIT_CORE, (v[0], v[1]))
PY
  fi
}
OPID=$(get pid); OLIM=$(get limit)
if [ -n "$OPID" ] && [ -n "$OLIM" ] && [ -d "$P/$OPID" ]; then
  pgrep -P "$OPID" 2>/dev/null | while read -r c; do setlim "$c" "$OLIM"; done
  if setlim "$OPID" "$OLIM"; then echo "restored=the core size limit of pid $OPID is back to ${OLIM%%:*}"; fi
elif [ -n "$OPID" ]; then
  echo "note=the server restarted while armed (pid $OPID is gone): the running one keeps the limit it started with until it next restarts"
fi
F=$(get unit_dropin)
if [ -n "$F" ] && [ -f "$F" ]; then
  rm -f "$F"; rmdir "${F%/*}" 2>/dev/null
  systemctl daemon-reload >/dev/null 2>&1
  echo "restored=removed $F (LimitCORE): the unit's own limit applies from its next start"
fi
F=$(get coredump_dropin)
if [ -n "$F" ] && [ -f "$F" ]; then rm -f "$F"; echo "restored=removed $F (systemd-coredump's size limits)"; fi
if grep -q '^core_pattern=' "$S/state"; then
  OP=$(get core_pattern)
  if printf '%s\n' "$OP" > "$P/sys/kernel/core_pattern"; then echo "restored=kernel.core_pattern is back to ${OP:-empty}"; fi
fi
F=$(get mycnf)
if [ -n "$F" ] && [ -f "$F" ]; then rm -f "$F"; echo "restored=removed $F (core-file): mysqld reads it at its next start"; fi
F=$(get mycnf_line)
if [ -n "$F" ] && [ -f "$F" ] && awk -v m="` + coreArmMyCnfMark + `" 'skip{skip=0; next} $0==m{skip=1; next} {print}' "$F" > "$F.dbcanvas-tmp" && cat "$F.dbcanvas-tmp" > "$F"; then
  rm -f "$F.dbcanvas-tmp"; echo "restored=took the marked core-file line out of $F: mysqld reads it at its next start"
fi
rm -f "$S/state"; rmdir "$S" 2>/dev/null
echo "disarmed=1"`

// coreArmCatch is one core the watcher caught.
type coreArmCatch struct {
	Path       string `json:"path"`
	Bytes      int64  `json:"bytes"`
	At         string `json:"at"` // the core's mtime
	Collecting bool   `json:"collecting"`
	CoreDir    string `json:"coreDir,omitempty"`
	Message    string `json:"message,omitempty"`
}

// coreArm is an armed node: what arming did, and what the watcher has seen since.
type coreArm struct {
	StackID  int64     `json:"stackId"`
	NodeID   string    `json:"nodeId"`
	Label    string    `json:"label"`
	Engine   string    `json:"engine"`
	VM       bool      `json:"vm"`
	Since    time.Time `json:"since"`
	SinceS   int64     `json:"sinceS"` // the node's clock when armed: cores newer than this count
	Pattern  string    `json:"corePattern,omitempty"`
	Limit    string    `json:"coreLimit,omitempty"` // soft:hard after arming
	Unit     string    `json:"unit,omitempty"`
	Ready    bool      `json:"ready"` // the next crash leaves a core now (else see Pending/Warnings)
	Changed  []string  `json:"changed,omitempty"`
	Pending  []string  `json:"pending,omitempty"` // applies when the server or its unit next starts
	Warnings []string  `json:"warnings,omitempty"`
	Checked  string    `json:"checked,omitempty"`
	Error    string    `json:"error,omitempty"` // the last look's, when it failed
	PID      string    `json:"pid,omitempty"`
	// Restarted: the server's pid changed while armed; NoCore counts the looks since with no core.
	Restarted string         `json:"restarted,omitempty"`
	NoCore    int            `json:"-"`
	Caught    []coreArmCatch `json:"caught,omitempty"`
	Seen      []string       `json:"seen,omitempty"` // core paths already handled (persisted, not shown)
}

var coreArms = struct {
	sync.Mutex
	loaded bool
	m      map[string]*coreArm
}{m: map[string]*coreArm{}}

func coreArmKey(stackID int64, nodeID string) string { return fmt.Sprintf("%d/%s", stackID, nodeID) }

func coreArmFile() string { return filepath.Join(coreReaderCacheDir(), "_armed.json") }

func coreArmLoadLocked() {
	if coreArms.loaded {
		return
	}
	coreArms.loaded = true
	var list []*coreArm
	if b, err := os.ReadFile(coreArmFile()); err == nil && json.Unmarshal(b, &list) == nil {
		for _, x := range list {
			if x != nil && x.NodeID != "" {
				coreArms.m[coreArmKey(x.StackID, x.NodeID)] = x
			}
		}
	}
}

func coreArmSaveLocked() {
	list := make([]*coreArm, 0, len(coreArms.m))
	for _, x := range coreArms.m {
		list = append(list, x)
	}
	sort.Slice(list, func(i, j int) bool {
		return coreArmKey(list[i].StackID, list[i].NodeID) < coreArmKey(list[j].StackID, list[j].NodeID)
	})
	b, err := json.MarshalIndent(list, "", " ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(coreArmFile()), 0o755)
	tmp := coreArmFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, coreArmFile())
	}
}

// coreArmView is an armed node as the API shows it (nodes[].armed of GET /api/gdb/cores).
func coreArmView(stackID int64, nodeID string) *coreArm {
	coreArms.Lock()
	defer coreArms.Unlock()
	coreArmLoadLocked()
	x := coreArms.m[coreArmKey(stackID, nodeID)]
	if x == nil {
		return nil
	}
	v := *x
	v.Seen = nil
	v.Caught = append([]coreArmCatch(nil), x.Caught...)
	return &v
}

func coreArmList() []*coreArm {
	coreArms.Lock()
	defer coreArms.Unlock()
	coreArmLoadLocked()
	out := make([]*coreArm, 0, len(coreArms.m))
	for _, x := range coreArms.m {
		out = append(out, x)
	}
	return out
}

// What the watcher runs on a node and does with a core; variables for the tests (a fake exec).
var (
	// coreArmExec runs a script on a node; tools sends the core writer and collector on stdin.
	coreArmExec = func(a *App, ctx context.Context, stackID int64, nodeID, script string, tools bool, timeout time.Duration) (string, error) {
		if tools {
			return a.coreNodeScript(ctx, stackID, nodeID, script, timeout)
		}
		return a.qrNodeScript(ctx, stackID, nodeID, script, timeout)
	}
	// coreArmCollect starts the collection of a caught core: whether it started, and where to.
	coreArmCollect = func(a *App, t qrFaultTarget, core string) (bool, string) {
		if !a.qrCollectCore(t, core) {
			return false, ""
		}
		return true, a.qrCollectDir(t)
	}
	coreArmNotify = func(a *App, stackID int64, severity, title, body, nodeID string) {
		a.notifyStack(stackID, "core.crash", severity, title, body, nodeID)
	}
)

// coreArmParse reads key=value lines; change/pending/warn/restored/note may repeat.
func coreArmParse(out string) (map[string]string, map[string][]string) {
	kv, multi := map[string]string{}, map[string][]string{}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimRight(ln, "\r")
		k, v, ok := strings.Cut(ln, "=")
		if !ok || strings.ContainsAny(k, " \t") {
			continue
		}
		switch k {
		case "change", "pending", "warn", "restored", "note":
			multi[k] = append(multi[k], v)
		default:
			kv[k] = v
		}
	}
	return kv, multi
}

// coreArmReady decides whether the next crash leaves a core as the node stands now, and why not.
func coreArmReady(engine string, vm bool, kv map[string]string) (bool, []string) {
	var why []string
	soft := strings.SplitN(kv["limit"], ":", 2)[0]
	if soft == "" || soft == "0" {
		why = append(why, "the server's core size limit is still 0: it could not be raised (a container needs --ulimit core=-1, or CAP_SYS_RESOURCE to raise its hard limit)")
	}
	pat := strings.TrimSpace(kv["pattern_now"])
	if pat == "" {
		pat = strings.TrimSpace(kv["pattern"])
	}
	if ok, reason := coreAbortEligible(coreNodeFacts{VM: vm, Engine: engine, Pattern: pat, Limit: "unlimited", CoreFile: true}); !ok {
		why = append(why, reason)
	} else if vm && strings.HasPrefix(pat, "|") && !strings.Contains(pat, "systemd-coredump") {
		why = append(why, fmt.Sprintf("kernel.core_pattern is %q: the core goes to that program; the watcher looks in /var/crash, /var/lib/apport/coredump and systemd-coredump's store", pat))
	}
	if engine == "mysql" && kv["corefile"] == "0" {
		why = append(why, "mysqld runs without core-file: a crash leaves no core until it restarts with it")
	}
	return len(why) == 0, why
}

// arm runs the arm script on the node and records the arm. A refusal (D11) is an error that says why.
func (a *App) coreArmNode(ctx context.Context, x *coreArm) error {
	vm := "0"
	if x.VM {
		vm = "1"
	}
	out, err := coreArmExec(a, ctx, x.StackID, x.NodeID, "ENGINE="+x.Engine+"\nVM="+vm+"\n"+coreArmScript, false, 2*time.Minute)
	if err != nil {
		return err
	}
	kv, multi := coreArmParse(out)
	if r := kv["refuse"]; r != "" {
		return &coreArmRefusal{r}
	}
	if kv["armed"] != "1" {
		return fmt.Errorf("the node did not answer as armed: %s", lastLines(out, 300))
	}
	x.Pattern, x.Limit, x.Unit, x.PID = kv["pattern_now"], kv["limit"], kv["unit"], kv["pid"]
	if x.Pattern == "" {
		x.Pattern = kv["pattern"]
	}
	x.Changed, x.Pending = multi["change"], multi["pending"]
	var why []string
	x.Ready, why = coreArmReady(x.Engine, x.VM, kv)
	x.Warnings = append(multi["warn"], why...)
	if x.Since.IsZero() {
		x.Since = time.Now().UTC()
		// the node's clock, for find -newermt: a minute back, for a clock a little behind ours
		x.SinceS = x.Since.Unix() - 60
	}
	coreArms.Lock()
	coreArmLoadLocked()
	if old := coreArms.m[coreArmKey(x.StackID, x.NodeID)]; old != nil {
		x.Since, x.SinceS, x.Seen, x.Caught = old.Since, old.SinceS, old.Seen, old.Caught
	}
	coreArms.m[coreArmKey(x.StackID, x.NodeID)] = x
	coreArmSaveLocked()
	coreArms.Unlock()
	return nil
}

type coreArmRefusal struct{ why string }

func (e *coreArmRefusal) Error() string { return e.why }

// coreDisarmNode puts the node back and forgets the arm. The words of what was put back are returned.
func (a *App) coreDisarmNode(ctx context.Context, stackID int64, nodeID string) ([]string, error) {
	out, err := coreArmExec(a, ctx, stackID, nodeID, coreDisarmScript, false, time.Minute)
	kv, multi := coreArmParse(out)
	if err == nil && kv["disarmed"] != "1" {
		err = fmt.Errorf("the node did not answer as disarmed: %s", lastLines(out, 300))
	}
	if err != nil {
		return nil, err
	}
	coreArms.Lock()
	coreArmLoadLocked()
	delete(coreArms.m, coreArmKey(stackID, nodeID))
	coreArmSaveLocked()
	coreArms.Unlock()
	return append(multi["restored"], multi["note"]...), nil
}

// coreArmPollOne looks at one armed node once, and catches what it finds.
func (a *App) coreArmPollOne(ctx context.Context, x *coreArm) {
	out, err := coreArmExec(a, ctx, x.StackID, x.NodeID, fmt.Sprintf("ENGINE=%s\nSINCE=%d\nUNIT=%s\n", x.Engine, x.SinceS, shQuote(x.Unit))+coreArmPollScript, false, 50*time.Second)
	coreArms.Lock()
	x.Checked = time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		x.Error = lastLines(err.Error(), 200) // the node may be restarting the server
		coreArms.Unlock()
		return
	}
	x.Error = ""
	kv, _ := coreArmParse(out)
	now, _ := strconv.ParseInt(kv["now"], 10, 64)
	pid := kv["pid"]
	if pid != "" && x.PID != "" && pid != x.PID {
		x.Restarted = fmt.Sprintf("the server restarted at %s (pid %s, then %s)", time.Now().UTC().Format(time.RFC3339), x.PID, pid)
		x.NoCore = 1
		if kv["lastexit"] == "clean" {
			x.Restarted += ", stopped by its unit (a restart someone asked for)"
			x.NoCore = 0 // no core expected, no bell
		}
	}
	if pid != "" {
		x.PID = pid
	}
	if kv["limit"] != "" {
		x.Limit = kv["limit"]
		// Ready again as the server stands now: after a restart mysqld has read the core-file that
		// arming added, and what was pending at the next start has happened.
		ready, why := coreArmReady(x.Engine, x.VM, map[string]string{"limit": x.Limit, "pattern": x.Pattern, "corefile": kv["corefile"]})
		if ready && !x.Ready {
			x.Pending = nil
		}
		x.Ready, x.Warnings = ready, why
	}
	seen := map[string]bool{}
	for _, s := range x.Seen {
		seen[s] = true
	}
	var found []coreArmCatch
	for _, ln := range strings.Split(out, "\n") {
		f := strings.SplitN(strings.TrimSpace(ln), "\t", 4)
		if len(f) != 4 || f[0] != "core" || !coreSafePath.MatchString(f[3]) || seen[f[3]] {
			continue
		}
		size, _ := strconv.ParseInt(f[1], 10, 64)
		mt, _ := strconv.ParseInt(f[2], 10, 64)
		if now > 0 && now-mt < coreArmSettleS {
			continue // still being written, or a take's abort waiter's to collect
		}
		if coreCollectClaimed(x.StackID, x.NodeID, f[3]) {
			x.Seen = append(x.Seen, f[3])
			continue
		}
		x.Seen = append(x.Seen, f[3])
		found = append(found, coreArmCatch{Path: f[3], Bytes: size, At: time.Unix(mt, 0).UTC().Format(time.RFC3339)})
	}
	if len(found) == 0 && x.NoCore > 0 {
		x.NoCore++
	}
	restartNoCore := ""
	if x.NoCore > coreArmNoCorePolls {
		restartNoCore, x.NoCore = x.Restarted, 0
	}
	if len(found) > 0 {
		x.NoCore = 0
	}
	coreArmLoadLocked()
	coreArmSaveLocked()
	label, engine := x.Label, x.Engine
	coreArms.Unlock()

	if restartNoCore != "" {
		coreArmNotify(a, x.StackID, "warning", "Server restarted with no core: "+label,
			restartNoCore+", and no core of it was found within two minutes. A kill by the OOM killer or SIGKILL leaves none (dmesg, the journal); else check the core size limit and core_pattern on the node.", x.NodeID)
	}
	for _, c := range found {
		a.coreArmCatchOne(ctx, x, label, engine, c)
	}
}

// coreArmCatchOne takes the beside files of a caught core, starts its collection, records it as a
// crash core and rings the bell.
func (a *App) coreArmCatchOne(ctx context.Context, x *coreArm, label, engine string, c coreArmCatch) {
	script := "ENGINE=" + engine + "\nCORE='" + c.Path + "'\n" + coreArmCatchScript
	if m := coreSDCName.FindStringSubmatch(path.Base(c.Path)); m != nil {
		script += "P=" + m[1] + "\n" + coreAbortInfoScript
	}
	if _, err := coreArmExec(a, ctx, x.StackID, x.NodeID, script, true, 2*time.Minute); err != nil {
		c.Message = "the files beside it were not taken: " + lastLines(err.Error(), 160)
	}
	t := qrFaultTarget{stackID: x.StackID, nodeID: x.NodeID, engine: engine, label: label}
	c.Collecting, c.CoreDir = coreArmCollect(a, t, c.Path)
	recordCoreQRLink(coreQRLink{Source: coreLinkCrash, Kind: "crash", Server: label, At: time.Now().UTC(),
		StackID: x.StackID, NodeID: x.NodeID, CorePath: c.Path, CoreDir: c.CoreDir, CrashAt: c.At})
	body := fmt.Sprintf("%s crashed and left %s (%s, written %s).", label, c.Path, humanBytes(float64(c.Bytes)), c.At)
	if c.Collecting {
		body += " It is being collected with its binary, libraries and the files beside it; open Diagnose, Core dump."
	} else {
		body += " It could not be collected automatically: collect it from the node's cores."
	}
	coreArms.Lock()
	x.Caught = append(x.Caught, c)
	if len(x.Caught) > 20 {
		x.Caught = x.Caught[len(x.Caught)-20:]
	}
	coreArmLoadLocked()
	coreArmSaveLocked()
	coreArms.Unlock()
	coreArmNotify(a, x.StackID, "error", "Crash core caught: "+label, body, x.NodeID)
}

// coreArmWatch polls every armed node every 30 s until ctx ends. An arm whose stack is gone is
// dropped; a node that is not running is looked at again next time.
func (a *App) coreArmWatch(ctx context.Context) {
	t := time.NewTicker(coreArmPollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.coreArmPollAll(ctx)
	}
}

func (a *App) coreArmPollAll(ctx context.Context) {
	for _, x := range coreArmList() {
		if a.store != nil {
			if _, err := a.store.GetStack(x.StackID); err != nil {
				coreArms.Lock()
				delete(coreArms.m, coreArmKey(x.StackID, x.NodeID))
				coreArmSaveLocked()
				coreArms.Unlock()
				continue
			}
		}
		pctx, cancel := context.WithTimeout(ctx, time.Minute)
		a.coreArmPollOne(pctx, x)
		cancel()
	}
}

// coreCollectClaims are the core paths a collection was started for (startCoreCollect), so the
// watcher does not collect a take's own core a second time: "stack/node/path" → when.
var coreCollectClaims sync.Map

func coreCollectClaim(stackID int64, nodeID, corePath string) {
	coreCollectClaims.Store(coreArmKey(stackID, nodeID)+"/"+corePath, time.Now())
}

func coreCollectClaimed(stackID int64, nodeID, corePath string) bool {
	v, ok := coreCollectClaims.Load(coreArmKey(stackID, nodeID) + "/" + corePath)
	return ok && time.Since(v.(time.Time)) < 24*time.Hour
}

// coreArmRequest is POST /api/gdb/cores/arm and DELETE /api/gdb/cores/arm.
type coreArmRequest struct {
	StackID int64  `json:"stackId"`
	NodeID  string `json:"nodeId"`
}

func (r coreArmRequest) validate() error {
	if r.StackID <= 0 {
		return fmt.Errorf("stackId is required")
	}
	if !coreNodeIDRe.MatchString(r.NodeID) {
		return fmt.Errorf("nodeId is required (a node of the stack)")
	}
	return nil
}

// coreArmRequestOf reads the request from the body, or from ?stackId=&nodeId= (a DELETE).
func coreArmRequestOf(r *http.Request) (coreArmRequest, error) {
	var req coreArmRequest
	if q := r.URL.Query(); q.Get("nodeId") != "" {
		req.StackID, _ = strconv.ParseInt(q.Get("stackId"), 10, 64)
		req.NodeID = q.Get("nodeId")
	} else if err := decode(r, &req); err != nil {
		return req, fmt.Errorf("invalid JSON: %v", err)
	}
	return req, req.validate()
}

// handleCoreArm is POST /api/gdb/cores/arm: wait for the next crash on a node.
func (a *App) handleCoreArm(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	req, err := coreArmRequestOf(r)
	if err != nil {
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
		writeErr(w, http.StatusBadRequest, "a crash core is waited for on a database server: "+req.NodeID+" is a "+node.Type+" node")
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
	x := &coreArm{StackID: req.StackID, NodeID: req.NodeID, Label: label, Engine: engine, VM: isLimaID(dep.ContainerID)}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if err := a.coreArmNode(ctx, x); err != nil {
		if _, refused := err.(*coreArmRefusal); refused {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, "arm "+label+": "+err.Error())
		return
	}
	msg := label + " is armed: the watcher looks for a new core every 30 s and collects it"
	if !x.Ready {
		msg = label + " is armed, but its next crash may leave no core yet: " + strings.Join(x.Warnings, "; ")
	}
	writeJSON(w, http.StatusOK, map[string]any{"armed": coreArmView(x.StackID, x.NodeID), "message": msg})
}

// handleCoreDisarm is DELETE /api/gdb/cores/arm: put back what arming changed.
func (a *App) handleCoreDisarm(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	req, err := coreArmRequestOf(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if coreArmView(req.StackID, req.NodeID) == nil {
		writeErr(w, http.StatusNotFound, "node "+req.NodeID+" is not armed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	put, err := a.coreDisarmNode(ctx, req.StackID, req.NodeID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "disarm: "+err.Error()+" (still armed; try again when the node runs)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"disarmed": true, "restored": put})
}

// coreArmOffer is whether Take a core offers "Wait for the next crash" on a node: on a VM always;
// on a container the arm checks core_pattern first and refuses where the core would land outside (D11).
func coreArmOffer(vm bool) coreCan {
	if vm {
		return coreCan{OK: true}
	}
	return coreCan{OK: true, Why: "checked when you arm: a container keeps a crash core only where the Docker host's core_pattern is a plain file name; otherwise use a VM node"}
}
