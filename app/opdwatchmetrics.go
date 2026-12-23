package main

import (
	"bytes"
	"math"
	"sort"
	"strconv"
	"strings"
)

// opdwatchmetrics.go: the operator's /metrics, read every second.
//
// controller-runtime counts each controller's passes by result and adds up how long they took. The
// difference between two readings is therefore a list of passes with their times, the quiet ones that
// log nothing included.

// opdwCtlMetrics is what one reading says of one controller.
type opdwCtlMetrics struct {
	Count   float64            // passes that ended
	Sum     float64            // seconds they took in all
	Results map[string]float64 // success | error | requeue | requeue_after
	Buckets map[float64]float64
	Adds    float64
	Depth   float64
	Active  float64 // workers in a pass now
	Workers float64
	Longest float64 // seconds the longest pass of now has run, as of the last half second
}

type opdwScrape struct {
	At int64 // ms: when it was asked for
	C  map[string]*opdwCtlMetrics
}

// opdwLabel reads one label out of `{a="x",b="y"}`.
func opdwLabel(labels, name string) string {
	at := strings.Index(labels, name+`="`)
	for at > 0 && labels[at-1] != '{' && labels[at-1] != ',' {
		next := strings.Index(labels[at+1:], name+`="`)
		if next < 0 {
			return ""
		}
		at += 1 + next
	}
	if at < 0 {
		return ""
	}
	v := labels[at+len(name)+2:]
	end := strings.IndexByte(v, '"')
	if end < 0 {
		return ""
	}
	return v[:end]
}

// opdwParseMetrics reads the lines that matter. ok is false when this is not a controller's endpoint.
func opdwParseMetrics(b []byte, at int64) (s *opdwScrape, ok bool) {
	s = &opdwScrape{At: at, C: map[string]*opdwCtlMetrics{}}
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line, b = b[:i], b[i+1:]
		} else {
			b = nil
		}
		if !bytes.HasPrefix(line, []byte("controller_runtime_")) && !bytes.HasPrefix(line, []byte("workqueue_")) {
			continue
		}
		open, end := bytes.IndexByte(line, '{'), bytes.LastIndexByte(line, '}')
		if open < 0 || end < open {
			continue
		}
		name, labels := string(line[:open]), string(line[open:end+1])
		words := strings.Fields(string(line[end+1:]))
		if len(words) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(words[0], 64)
		if err != nil {
			continue
		}
		ctl := opdwLabel(labels, "controller")
		if ctl == "" {
			ctl = opdwLabel(labels, "name")
		}
		if ctl == "" {
			continue
		}
		c := s.C[ctl]
		if c == nil {
			c = &opdwCtlMetrics{Results: map[string]float64{}, Buckets: map[float64]float64{}}
			s.C[ctl] = c
		}
		switch name {
		case "controller_runtime_reconcile_total":
			c.Results[opdwLabel(labels, "result")] = v
			ok = true
		case "controller_runtime_reconcile_time_seconds_sum":
			c.Sum = v
		case "controller_runtime_reconcile_time_seconds_count":
			c.Count = v
		case "controller_runtime_reconcile_time_seconds_bucket":
			if le, err := strconv.ParseFloat(opdwLabel(labels, "le"), 64); err == nil {
				c.Buckets[le] = v
			}
		case "controller_runtime_active_workers":
			c.Active, ok = v, true
		case "controller_runtime_max_concurrent_reconciles":
			c.Workers = v
		case "workqueue_adds_total":
			c.Adds = v
		case "workqueue_depth":
			c.Depth += v // one a priority, in newer versions
		case "workqueue_longest_running_processor_seconds":
			c.Longest = v
		}
	}
	return s, ok
}

// opdwRun is one pass as the metrics know it. It started between Lo and Hi.
type opdwRun struct {
	Controller string
	DurMs      float64
	Result     string
	Lo, Hi     int64
	At         int64 // when it was seen to have ended
}

// opdwCtlSince is what is remembered of a controller between readings: the pass it is in now.
type opdwCtlSince struct {
	open   bool
	lo, hi int64
}

const opdwRunsMax = 40 // passes taken from one reading: a controller that spins makes hundreds

// opdwRuns lists the passes that ended between two readings, oldest first.
func opdwRuns(was, now *opdwScrape, since map[string]*opdwCtlSince) (out []opdwRun) {
	for _, name := range sortedCtls(now.C) {
		c := now.C[name]
		st := since[name]
		if st == nil {
			st = &opdwCtlSince{}
			since[name] = st
		}
		p := (*opdwCtlMetrics)(nil)
		if was != nil {
			p = was.C[name]
		}
		if p == nil || c.Count < p.Count {
			*st = opdwCtlSince{} // the first reading, or the operator started again
			continue
		}
		if n := int(c.Count - p.Count); n > 0 {
			results := opdwResults(p, c, n)
			durs := opdwDurations(p, c, n)
			if skip := n - opdwRunsMax; skip > 0 {
				results, durs, n = results[skip:], durs[skip:], opdwRunsMax
			}
			rest := 0.0
			for _, d := range durs {
				rest += d
			}
			done := 0.0
			for i := 0; i < n; i++ {
				rest -= durs[i]
				r := opdwRun{Controller: name, DurMs: durs[i], Result: results[i], At: now.At}
				// It ended after the reading before this one, and left time for those after it.
				endLo, endHi := float64(was.At)+done, float64(now.At)-rest
				if endHi < endLo {
					endLo, endHi = endHi, endLo
				}
				r.Lo, r.Hi = int64(endLo-durs[i]), int64(endHi-durs[i])
				if i == 0 && st.open {
					if lo, hi := max(r.Lo, st.lo), min(r.Hi, st.hi); lo <= hi {
						r.Lo, r.Hi = lo, hi
					}
				}
				done += durs[i]
				out = append(out, r)
			}
			*st = opdwCtlSince{}
		}
		if c.Active > 0 {
			hi := now.At - int64(c.Longest*1000)
			if !st.open {
				*st = opdwCtlSince{open: true, lo: was.At, hi: hi}
				if hi < was.At {
					st.lo = hi - 500
				}
			} else if hi < st.hi && c.Longest > 0 {
				st.hi = max(hi, st.lo)
			}
		} else {
			st.open = false
		}
	}
	return out
}

func sortedCtls(m map[string]*opdwCtlMetrics) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// opdwResults is what n passes returned. In which order is not known: errors come first, as what
// follows an error in the same second is its retry.
func opdwResults(was, now *opdwCtlMetrics, n int) []string {
	out := make([]string, 0, n)
	for _, r := range []string{"error", "requeue", "requeue_after", "success"} {
		for d := now.Results[r] - was.Results[r]; d > 0.5 && len(out) < n; d-- {
			out = append(out, r)
		}
	}
	for len(out) < n {
		out = append(out, "")
	}
	return out
}

// opdwDurations splits the time of n passes, in ms: by the histogram's buckets, the longest one
// taking what is left so that the sum is right.
func opdwDurations(was, now *opdwCtlMetrics, n int) []float64 {
	total := math.Max(0, (now.Sum-was.Sum)*1000)
	out := make([]float64, 0, n)
	if n == 1 {
		return append(out, total)
	}
	les := make([]float64, 0, len(now.Buckets))
	for le := range now.Buckets {
		les = append(les, le)
	}
	sort.Float64s(les)
	below, lo := 0.0, 0.0
	for _, le := range les {
		d := now.Buckets[le] - was.Buckets[le]
		for ; below < d-0.5 && len(out) < n; below++ {
			if math.IsInf(le, 1) {
				out = append(out, lo*1000)
			} else {
				out = append(out, (lo+le)/2*1000)
			}
		}
		lo = le
	}
	if len(out) < n {
		out = out[:0]
		for i := 0; i < n; i++ {
			out = append(out, total/float64(n))
		}
		return out
	}
	sum := 0.0
	for _, d := range out {
		sum += d
	}
	if sum > 0 {
		for i := range out {
			out[i] *= total / sum
		}
	}
	return out
}

// ---------------------------------------------------------------- two clocks

// opdwClock is how far the operator's clock is ahead of ours, from the Date header of its answers.
// That header has whole seconds; many of them, asked at different parts of a second, narrow it down.
type opdwClock struct {
	lo, hi int64
	set    bool
}

// saw takes one answer: date is the header's time, asked and answered our own, all in ms.
func (c *opdwClock) saw(date, asked, answered int64) {
	lo, hi := date-answered, date+1000-asked
	if !c.set || max(lo, c.lo) > min(hi, c.hi) {
		c.lo, c.hi, c.set = lo, hi, true // the first, or a clock that was set
		return
	}
	c.lo, c.hi = max(lo, c.lo), min(hi, c.hi)
}

// ahead is 0 unless the clocks are known to differ.
func (c *opdwClock) ahead() int64 {
	if !c.set || (c.lo <= 0 && c.hi >= 0) {
		return 0
	}
	return (c.lo + c.hi) / 2
}
