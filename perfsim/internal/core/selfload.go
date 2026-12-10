package core

// selfload.go — is the sim itself the bottleneck?
//
// A load generator that runs out of CPU reports the database as slow: its
// open-model arrivals go out late (schedule lag), its timers fire late, and the
// latency it measures includes its own queueing. Every result is then wrong in
// the same direction, so the sim measures its own CPU each second, puts it on
// the timeline, and says so in an event while it is near the limit.

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// selfCPU reads this process's CPU time (user+system) from /proc; ok is false
// where there is no /proc (a sim run by hand on a Mac).
func selfCPU() (time.Duration, bool) {
	b, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0, false
	}
	// The command may contain spaces: fields start after the last ')'.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	// utime and stime are fields 14 and 15 of the whole line: 12 and 13 here.
	if len(f) < 13 {
		return 0, false
	}
	ut, e1 := strconv.ParseUint(f[11], 10, 64)
	st, e2 := strconv.ParseUint(f[12], 10, 64)
	if e1 != nil || e2 != nil {
		return 0, false
	}
	const clkTck = 100 // USER_HZ on every Linux the image runs on
	return time.Duration(ut+st) * time.Second / clkTck, true
}

// selfLoad turns successive CPU readings into the share of the CPUs the sim
// may use (GOMAXPROCS), 0..1.
type selfLoad struct {
	last   time.Duration
	lastAt time.Time
	ok     bool
	// busySince is when the sim first went over the limit in the current
	// stretch, warned whether the event was given.
	busySince time.Time
	warned    bool
}

const (
	selfBusyCPU  = 0.85 // of GOMAXPROCS
	selfBusyLag  = 20.0 // ms of open-model schedule lag at p99 with no queue
	selfBusyHold = 5 * time.Second
)

func (s *selfLoad) sample(now time.Time) float64 {
	cpu, ok := selfCPU()
	if !ok {
		return -1
	}
	defer func() { s.last, s.lastAt, s.ok = cpu, now, true }()
	if !s.ok {
		return 0
	}
	el := now.Sub(s.lastAt)
	if el <= 0 {
		return 0
	}
	return float64(cpu-s.last) / float64(el) / float64(runtime.GOMAXPROCS(0))
}

// busy says whether this second shows the sim at its own limit: its CPU near
// the limit, or arrivals going out late although nothing is queued (so the
// lateness is the sim's, not the pool's).
func selfBusy(p Point) bool {
	return p.SimCPU >= selfBusyCPU || (p.Off > 0 && p.Queue == 0 && p.SLag >= selfBusyLag)
}

// update returns the event to give, if any: once when the sim has been at its
// limit for selfBusyHold, once when it is back.
func (s *selfLoad) update(p Point, now time.Time) (level, text string) {
	if selfBusy(p) {
		if s.busySince.IsZero() {
			s.busySince = now
		}
		if !s.warned && now.Sub(s.busySince) >= selfBusyHold {
			s.warned = true
			why := "its CPU is near the limit"
			if p.SimCPU < selfBusyCPU {
				why = "arrivals go out late with nothing queued"
			}
			return "warn", "The sim itself is near its limit (" + why + "): latency and throughput measured now include the sim's own delay. Lower the rate or the workers, or give the sim more CPU."
		}
		return "", ""
	}
	s.busySince = time.Time{}
	if s.warned {
		s.warned = false
		return "ok", "The sim is back under its limit."
	}
	return "", ""
}
