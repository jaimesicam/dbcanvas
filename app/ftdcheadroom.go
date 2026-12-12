package main

// Headroom: how close each resource came to its limit over a window.
//
// A finding says what went wrong. Headroom says what did not, yet: a process whose CPU
// peaked at 92% and whose connections at 15% of the limit has one resource to watch and
// one to forget. Each is given as its typical level (the median) and its peak (the 99th
// percentile of the window's buckets, so one stray sample does not set it) against the
// limit it is measured against.

import (
	"math"
	"sort"
	"strings"
)

// fdHead is one resource.
type fdHead struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Typical and Peak are shares of the limit (0..1) for every resource but the oplog
	// window, where they are seconds and Limit is empty.
	Typical float64 `json:"typical"`
	Peak    float64 `json:"peak"`
	// Limit names what the share is of; Note says what the reading means.
	Limit string `json:"limit"`
	Note  string `json:"note,omitempty"`
	Scope string `json:"scope"` // process | host
}

const fdHeadBuckets = 300

func fdHeadStats(v []float64) (typ, peak float64, ok bool) {
	var s []float64
	for _, x := range v {
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			s = append(s, x)
		}
	}
	if len(s) < 3 {
		return 0, 0, false
	}
	sort.Float64s(s)
	return s[len(s)/2], s[int(math.Min(float64(len(s)-1), math.Ceil(0.99*float64(len(s)-1))))], true
}

// headroom measures the capture's resources over [from, to].
func (c *fsCapture) headroom(from, to float64) []fdHead {
	a := c.anatomy()
	if from <= 0 || from < a.From {
		from = a.From
	}
	if to <= 0 || to > a.To {
		to = a.To
	}
	if to <= from {
		return nil
	}
	cpu := []string{"user_ms", "nice_ms", "system_ms", "idle_ms", "iowait_ms", "irq_ms", "softirq_ms", "steal_ms"}
	names := []string{
		"systemMetrics.memory.MemAvailable_kb", "systemMetrics.memory.MemTotal_kb",
		"serverStatus.connections.current", "serverStatus.connections.available",
		wt + "cache.bytes currently in the cache", wt + "cache.maximum bytes configured", wt + "cache.tracked dirty bytes in the cache",
		"serverStatus.queues.execution.write.normalPriority.out", "serverStatus.queues.execution.write.normalPriority.totalTickets",
		"serverStatus.queues.execution.read.normalPriority.out", "serverStatus.queues.execution.read.normalPriority.totalTickets",
		"serverStatus.oplog.latestOptime", "serverStatus.oplog.earliestOptime", "serverStatus.oplogTruncation.truncateCount",
	}
	for _, k := range cpu {
		names = append(names, "systemMetrics.cpu."+k)
	}
	for _, d := range a.Disks {
		names = append(names, "systemMetrics.disks."+d+".io_time_ms")
	}
	var have []string
	for _, n := range names {
		if c.has(n) {
			have = append(have, n)
		}
	}
	_, bk, err := c.buckets(have, from, to, fdHeadBuckets)
	if err != nil {
		return nil
	}
	col := map[string]*fsBuckets{}
	for i := range bk {
		col[bk[i].Name] = &bk[i]
	}
	n := 0
	for _, b := range col {
		n = len(b.Avg)
		break
	}
	series := func(f func(i int) float64) []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = f(i)
		}
		return v
	}
	val := func(name string, i int, which string) float64 {
		b := col[name]
		if b == nil {
			return math.NaN()
		}
		var src []float64
		switch which {
		case "rate":
			src = b.Rate
		case "max":
			src = b.Max
		case "min":
			src = b.Min
		default:
			src = b.Avg
		}
		if src == nil || i >= len(src) || src[i] >= fgSentry {
			return math.NaN()
		}
		return src[i]
	}
	var out []fdHead
	add := func(key, label, limit, scope string, v []float64, note func(typ, peak float64) string) {
		typ, peak, ok := fdHeadStats(v)
		if !ok {
			return
		}
		h := fdHead{Key: key, Label: label, Typical: typ, Peak: peak, Limit: limit, Scope: scope}
		if note != nil {
			h.Note = note(typ, peak)
		}
		out = append(out, h)
	}
	if col["systemMetrics.cpu.idle_ms"] != nil {
		add("cpu", "CPU of the host", "all its cores", "host", series(func(i int) float64 {
			total := 0.0
			for _, k := range cpu {
				if r := val("systemMetrics.cpu."+k, i, "rate"); !math.IsNaN(r) {
					total += r
				}
			}
			idle := val("systemMetrics.cpu.idle_ms", i, "rate")
			if total <= 0 || math.IsNaN(idle) {
				return math.NaN()
			}
			return 1 - idle/total
		}), nil)
	}
	add("memory", "Memory of the host", "its memory", "host", series(func(i int) float64 {
		av, tot := val("systemMetrics.memory.MemAvailable_kb", i, "min"), val("systemMetrics.memory.MemTotal_kb", i, "max")
		if !(tot > 0) {
			return math.NaN()
		}
		return 1 - av/tot
	}), nil)
	if len(a.Disks) > 0 {
		busiest, bestPeak := "", -1.0
		var bestV []float64
		for _, d := range a.Disks {
			v := series(func(i int) float64 {
				r := val("systemMetrics.disks."+d+".io_time_ms", i, "rate")
				return math.Min(1, r/1000)
			})
			if _, p, ok := fdHeadStats(v); ok && p > bestPeak {
				busiest, bestPeak, bestV = d, p, v
			}
		}
		if bestV != nil {
			add("disk", "Disk "+busiest, "the time it was busy", "host", bestV, func(typ, peak float64) string {
				if peak >= 0.9 {
					return "Busy nearly all the time at its peak: on a single disk that is its limit; on an array or a cloud volume it may not be, and the latency of its requests says more."
				}
				return ""
			})
		}
	}
	add("connections", "Connections", "the limit", "process", series(func(i int) float64 {
		cur, av := val("serverStatus.connections.current", i, "max"), val("serverStatus.connections.available", i, "min")
		if math.IsNaN(cur) || math.IsNaN(av) || cur+av <= 0 {
			return math.NaN()
		}
		return cur / (cur + av)
	}), nil)
	add("cache", "Cache in use", "the cache", "process", series(func(i int) float64 {
		used, max := val(wt+"cache.bytes currently in the cache", i, "max"), val(wt+"cache.maximum bytes configured", i, "max")
		if !(max > 0) {
			return math.NaN()
		}
		return used / max
	}), func(typ, peak float64) string {
		if peak >= 0.75 {
			return "A full cache is normal: the engine keeps it at about 80% and evicts above that. What matters is whether operations had to wait to read into it."
		}
		return ""
	})
	add("dirty", "Cache dirty", "the 20% at which clients must evict", "process", series(func(i int) float64 {
		d, max := val(wt+"cache.tracked dirty bytes in the cache", i, "max"), val(wt+"cache.maximum bytes configured", i, "max")
		if !(max > 0) {
			return math.NaN()
		}
		return d / max / 0.20
	}), nil)
	for _, k := range []string{"write", "read"} {
		p := "serverStatus.queues.execution." + k + ".normalPriority."
		add("tickets-"+k, strings.ToUpper(k[:1])+k[1:]+" tickets in use", "the tickets", "process", series(func(i int) float64 {
			o, t := val(p+"out", i, "max"), val(p+"totalTickets", i, "max")
			if !(t > 0) {
				return math.NaN()
			}
			return o / t
		}), func(typ, peak float64) string {
			if peak >= 1 {
				return "All tickets were taken at its peak: operations queued for admission. Since 8.0 the number of tickets moves with the load, so this is a symptom of slow work rather than a limit to raise."
			}
			return ""
		})
	}
	// The oplog window: how long a member can be away and still catch up.
	win := series(func(i int) float64 {
		l, e := val("serverStatus.oplog.latestOptime", i, "max"), val("serverStatus.oplog.earliestOptime", i, "min")
		if !(l > 0) || !(e > 0) || l < e {
			return math.NaN()
		}
		return l - e
	})
	// Until the oplog first reaches its size it is truncated never, and its window is
	// only how long the set has existed: a short one at start-up is not a limit.
	truncated := c.has("serverStatus.oplogTruncation.truncateCount")
	if m := c.metric("serverStatus.oplogTruncation.truncateCount"); m == nil || m.Max <= 0 {
		truncated = false
	}
	last := math.NaN()
	for i := len(win) - 1; i >= 0; i-- {
		if !math.IsNaN(win[i]) {
			last = win[i]
			break
		}
	}
	if !math.IsNaN(last) {
		h := fdHead{Key: "oplog", Label: "Oplog window", Typical: last, Peak: last, Scope: "process"}
		if truncated {
			lo := math.Inf(1)
			for i, x := range win {
				// Only once it has been truncated is the oplog at its size.
				if !math.IsNaN(x) && x < lo && val("serverStatus.oplogTruncation.truncateCount", i, "max") > 0 {
					lo = x
				}
			}
			if !math.IsInf(lo, 1) {
				h.Peak = lo
			}
			h.Note = "The oplog held " + fgDur(h.Peak) + " of writes at its shortest. A member away for longer than that cannot catch up from it and needs a full initial sync."
		} else {
			h.Note = "The oplog has not reached its size yet: it holds every write since the set began, " + fgDur(last) + ". How long it will hold once full depends on the write rate then."
		}
		out = append(out, h)
	}
	return out
}
