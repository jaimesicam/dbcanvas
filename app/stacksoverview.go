package main

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"syscall"
	"time"
)

// stacksoverview.go — what the Stacks home page shows beside each stack, in one request: the
// last hour of its load (summed CPU per watcher sample), its open alerts, and how busy this
// machine is. The list itself is GET /api/stacks?detail=1; this is the part that would
// otherwise be one history request per row.
//
// Everything comes from what is already recorded — the watcher's samples and alerts
// (livewatch.go) and the dashboard's container sample (dashboard.go) — so opening the page
// starts no new work. A stack the watcher has no samples for (the history sampler is off,
// or it is not deployed) has no load line, which the page shows as such.

// overviewPoints is how many points a load line has: the hour is bucketed into this many, the
// highest sample of each bucket kept, so a brief spike still shows at sparkline size.
const overviewPoints = 30

type overviewAlert struct {
	NodeID   string `json:"nodeId"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Opened   int64  `json:"openedAt"`
}

type stackOverview struct {
	Load   []float64       `json:"load"` // CPU %, summed over the stack's nodes; oldest first
	Alerts []overviewAlert `json:"alerts"`
}

// hostLoad is this machine: CPU and memory as the containers use them against what the
// container host has, and the disk the data folder is on. Zeroes are "unknown".
type hostLoad struct {
	CPUPct    float64 `json:"cpuPct"`
	MemUsed   int64   `json:"memUsed"`
	MemTotal  int64   `json:"memTotal"`
	DiskUsed  int64   `json:"diskUsed"`
	DiskTotal int64   `json:"diskTotal"`
}

// loadSeries buckets one stack's samples (unix seconds → summed CPU) into n points between
// from and to. A bucket with no sample repeats the one before it, so a gap in sampling does not
// draw as a drop to zero; buckets before the first sample are left out.
func loadSeries(at map[int64]float64, from, to int64, n int) []float64 {
	if len(at) == 0 || to <= from || n <= 0 {
		return []float64{}
	}
	span := float64(to-from) / float64(n)
	buckets := make([]float64, n)
	seen := make([]bool, n)
	for t, v := range at {
		if t < from || t >= to { // checked first: int() truncates toward zero, so -0.5 would be bucket 0
			continue
		}
		i := min(int(float64(t-from)/span), n-1)
		if !seen[i] || v > buckets[i] {
			buckets[i], seen[i] = v, true
		}
	}
	out := []float64{}
	started := false
	for i := range buckets {
		if !seen[i] {
			if started {
				out = append(out, out[len(out)-1])
			}
			continue
		}
		started = true
		out = append(out, buckets[i])
	}
	return out
}

// stackLoads reads the summed CPU of every stack's samples since a time: stack → at → CPU %.
func (s *Store) stackLoads(since int64) (map[int64]map[int64]float64, error) {
	rows, err := s.db.Query(`SELECT stack_id, at, SUM(cpu) FROM live_samples WHERE at>=? AND cpu IS NOT NULL GROUP BY stack_id, at`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[int64]float64{}
	for rows.Next() {
		var id, at int64
		var cpu float64
		if err := rows.Scan(&id, &at, &cpu); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[int64]float64{}
		}
		out[id][at] = cpu
	}
	return out, rows.Err()
}

func (a *App) hostLoad(ctx context.Context) hostLoad {
	var h hostLoad
	for _, row := range a.sampleStats(ctx) {
		if row.State == "running" {
			h.CPUPct += row.CPUPercent
			h.MemUsed += row.MemUsed
		}
	}
	if a.docker != nil {
		if ncpu, mem := a.docker.HostResources(ctx); ncpu > 0 {
			h.CPUPct /= float64(ncpu) // Docker's figure is per core: 100% is one
			h.MemTotal = mem
		}
	}
	if dir, err := dataDir(); err == nil {
		var fs syscall.Statfs_t
		if syscall.Statfs(dir, &fs) == nil {
			h.DiskTotal = int64(fs.Blocks) * int64(fs.Bsize)
			h.DiskUsed = h.DiskTotal - int64(fs.Bfree)*int64(fs.Bsize)
		}
	}
	return h
}

func (a *App) handleStacksOverview(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	stacks, err := a.store.ListStacks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to list stacks")
		return
	}
	stacks = filterStacksForToken(r, stacks)
	now := time.Now().Unix()
	from := now - 3600
	loads, _ := a.store.stackLoads(from)
	out := map[string]stackOverview{}
	for _, s := range stacks {
		ov := stackOverview{Load: loadSeries(loads[s.ID], from, now, overviewPoints), Alerts: []overviewAlert{}}
		if al, err := a.store.LiveAlerts(s.ID); err == nil {
			for _, x := range al {
				ov.Alerts = append(ov.Alerts, overviewAlert{NodeID: x.NodeID, Kind: x.Kind, Severity: x.Severity, Title: x.Title, Opened: x.OpenedAt})
			}
			sort.Slice(ov.Alerts, func(i, j int) bool { return ov.Alerts[i].Opened > ov.Alerts[j].Opened })
		}
		out[strconv.FormatInt(s.ID, 10)] = ov
	}
	writeJSON(w, http.StatusOK, map[string]any{"stacks": out, "host": a.hostLoad(r.Context()), "minutes": 60})
}
