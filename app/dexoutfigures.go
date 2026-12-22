package main

// Database Explorer — the figures of the node behind an error about disk or memory. The server knows
// neither how much space is left nor what its container may use, so both are read on the node.

import (
	"context"
	"strconv"
	"strings"
)

// dexOutDiskScript answers "disk <mount> <size> <used> <free> <use%>" in kB for the data directory
// and the temporary one, and "inodes <mount> <total> <free>". A name that is not there is skipped.
const dexOutDiskScript = `for d in "$DIR" /var/lib/mysql /var/lib/pgsql /var/lib/postgresql /var/lib/mongo /var/lib/mongodb /var/lib/valkey /var/lib/redis; do
  [ -n "$d" ] && [ -d "$d" ] && break
done
seen=
for p in "$d" "${TMPD:-/tmp}"; do
  m=$(df -Pk "$p" 2>/dev/null | awk 'NR==2{print $6}')
  [ -n "$m" ] || continue
  case " $seen " in *" $m "*) continue ;; esac
  seen="$seen $m"
  df -Pk "$p" | awk 'NR==2{print "disk", $6, $2, $3, $4, $5}'
  df -Pi "$p" 2>/dev/null | awk 'NR==2{print "inodes", $6, $2, $4}'
done
true`

// dexOutMemScript reads the container's limit and use (cgroup v2, then v1), the machine's memory, and
// what the server's processes hold.
const dexOutMemScript = `g() { cat "$1" 2>/dev/null | head -1; }
L=$(g /sys/fs/cgroup/memory.max); U=$(g /sys/fs/cgroup/memory.current)
[ -n "$L" ] || { L=$(g /sys/fs/cgroup/memory/memory.limit_in_bytes); U=$(g /sys/fs/cgroup/memory/memory.usage_in_bytes); }
echo "limit $L"; echo "used $U"
awk '/^oom_kill /{print "killed", $2}' /sys/fs/cgroup/memory.events 2>/dev/null
awk '/^MemTotal/{print "total", $2*1024} /^MemAvailable/{print "available", $2*1024} /^SwapFree/{print "swapfree", $2*1024}' /proc/meminfo
P=$(pgrep -x "mysqld|mariadbd|postgres|mongod|mongos|valkey-server|redis-server")
s=0; for p in $P; do r=$(awk '/^Pss:/{print $2; exit}' /proc/$p/smaps_rollup 2>/dev/null); [ -n "$r" ] || r=$(awk '/^VmRSS/{print $2}' /proc/$p/status 2>/dev/null); s=$((s + ${r:-0})); done
echo "server $((s * 1024))"`

func dexOutDiskFigures(out string) (figs []dexProp, points []string) {
	for _, ln := range strings.Split(out, "\n") {
		f := strings.Fields(ln)
		n := func(i int) int64 { v, _ := strconv.ParseInt(f[i], 10, 64); return v }
		switch {
		case len(f) == 6 && f[0] == "disk":
			figs = append(figs, dexProp{Label: "Free on " + f[1], Value: byteSizeLabel(n(4)<<10) + " of " + byteSizeLabel(n(2)<<10) + ", " + f[5] + " used"})
			if n(2) > 0 && n(4)*100 < n(2)*2 {
				points = append(points, f[1]+" on this node is full.")
			}
		case len(f) == 4 && f[0] == "inodes" && n(2) > 0:
			if n(3)*100 < n(2)*2 {
				figs = append(figs, dexProp{Label: "Files that still fit on " + f[1], Value: f[3] + " of " + f[2]})
				points = append(points, f[1]+" on this node has no room for more files, whatever space is free.")
			}
		}
	}
	return figs, points
}

func dexOutMemFigures(out string) (figs []dexProp, points []string) {
	v := map[string]int64{}
	for _, ln := range strings.Split(out, "\n") {
		if f := strings.Fields(ln); len(f) == 2 {
			if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				v[f[0]] = n
			}
		}
	}
	add := func(label string, n int64) { figs = append(figs, dexProp{Label: label, Value: byteSizeLabel(n)}) }
	if v["server"] > 0 {
		add("The server uses", v["server"])
	}
	// cgroup v1 writes "no limit" as a number near 2^63.
	if l := v["limit"]; l > 0 && (v["total"] == 0 || l < v["total"]) {
		add("The node's limit", l)
		add("The node uses", v["used"])
		if v["used"]*100 > l*95 {
			points = append(points, "This node is close to its memory limit. File cache counts too, and is given back when needed.")
		}
	} else if v["total"] > 0 {
		figs = append(figs, dexProp{Label: "The node's limit", Value: "none"})
	}
	if v["total"] > 0 {
		add("Memory of the machine", v["total"])
		add("Free there", v["available"])
	}
	if n := v["killed"]; n > 0 {
		points = append(points, "The kernel has ended "+strconv.FormatInt(n, 10)+" "+plural(int(n), "process", "processes")+" on this node for lack of memory since it started.")
	}
	return figs, points
}

// dexOutNodeFigures adds a node's own figures to an error about disk or memory. It says why when they
// cannot be read, and is asked also when the server itself does not answer.
func (a *App) dexOutNodeFigures(ctx context.Context, h *dexErrorHelp, t dexTarget, server, need string) {
	n, err := a.dexOutNodeOf(ctx, t, server)
	if err != nil {
		h.say("The node's figures were not read: %s.", err.Error())
		return
	}
	dir, tmp := "", ""
	for _, f := range h.Figures {
		switch f.Label {
		case "datadir", "data_directory", "dbPath", "dir":
			dir = f.Value
		case "tmpdir":
			tmp = f.Value
		}
	}
	script, env := dexOutDiskScript, []string{"DIR=" + dir, "TMPD=" + tmp}
	if need == "memory" {
		script, env = dexOutMemScript, nil
	}
	res, err := a.dialEngine(n.StackID, n.containerID).Exec(ctx, n.containerID, []string{"sh", "-c", script}, env)
	if err != nil || res.Code != 0 {
		h.say("The figures of node %s could not be read.", n.Label)
		return
	}
	var figs []dexProp
	var points []string
	if need == "memory" {
		figs, points = dexOutMemFigures(res.Stdout)
		h.Title = "Memory of " + n.Label + " and its server"
	} else {
		figs, points = dexOutDiskFigures(res.Stdout)
		h.Title = "Disk space of " + n.Label
	}
	h.Figures = append(figs, h.Figures...)
	h.Points = append(points, h.Points...)
	h.Page = "node"
}
