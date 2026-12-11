package main

import "testing"

func gateBP(req, missPct float64, n int) *vsSeries {
	s := &vsSeries{}
	for i := 0; i < n; i++ {
		s.Points = append(s.Points, vsPoint{T: int64(i), V: map[string]float64{
			"readReqPerSec": req, "diskReadPerSec": req * missPct / 100, "missRatioPct": missPct,
			"freePages": 0, "totalPages": 8192, "dataPages": 8000, "dirtyPages": 10}})
	}
	return s
}

// A miss ratio over a handful of reads, on a server still warming up, or from a few
// samples is held, and listed with the gate that held it.
func TestGatesHoldBufferPoolFindings(t *testing.T) {
	cases := []struct {
		name string
		m    *vsModel
		gate string
	}{
		{"activity", &vsModel{Series: map[string]*vsSeries{"bufferPool": gateBP(40, 10, 30)}, Capture: &vsCapture{}}, "activity"},
		{"warm-up", &vsModel{Series: map[string]*vsSeries{"bufferPool": gateBP(5000, 10, 30)}, Capture: &vsCapture{Warmup: true, UptimeAtStart: 90}}, "warm-up"},
		{"coverage", &vsModel{Series: map[string]*vsSeries{"bufferPool": gateBP(5000, 10, 5)}, Capture: &vsCapture{}}, "coverage"},
	}
	for _, c := range cases {
		c.m.Available = map[string]bool{}
		c.m.vars = map[string]string{}
		computeVerdicts(c.m)
		computeAdvisors(c.m)
		applyGates(c.m)
		if v := c.m.Advisors["bufferPoolReads"]; v.Level != vsInfo {
			t.Errorf("%s: bufferPoolReads should be held to info, got %s", c.name, v.Level)
		}
		found := false
		for _, h := range c.m.Held {
			if h.ID == "bufferPoolReads" && h.Gate == c.gate {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no held entry with gate %s: %+v", c.name, c.gate, c.m.Held)
		}
	}
	// Enough reads, enough samples, warm: the finding stands.
	m := &vsModel{Series: map[string]*vsSeries{"bufferPool": gateBP(5000, 10, 30)}, Capture: &vsCapture{}, Available: map[string]bool{}, vars: map[string]string{}}
	computeAdvisors(m)
	applyGates(m)
	if v := m.Advisors["bufferPoolReads"]; v.Level != vsCrit {
		t.Errorf("an ungated 10%% miss ratio should stand as crit, got %s", v.Level)
	}
}

// One second of row-lock waits is a moment, not a verdict.
func TestGatePersistence(t *testing.T) {
	s := &vsSeries{}
	for i := 0; i < 30; i++ {
		v := 0.0
		if i == 10 {
			v = 50
		}
		s.Points = append(s.Points, vsPoint{T: int64(i), V: map[string]float64{"perSec": v}})
	}
	frac, run := vsPersistence(s, "perSec", func(x float64) bool { return x >= 1 })
	if run != 1 || frac > 0.05 {
		t.Fatalf("persistence of a single burst: frac %.2f run %d", frac, run)
	}
	gate, _ := gatePersist("rowLockWaits", "perSec", 1)(&vsModel{Series: map[string]*vsSeries{"rowLockWaits": s}}, &vsVerdict{})
	if gate != "persistence" {
		t.Errorf("a one-second burst should fail the persistence gate, got %q", gate)
	}
}

// Threads_running is judged against the CPUs, net of replication threads, and by what the
// CPUs were doing.
func TestThreadsRunningRelative(t *testing.T) {
	cpu := func(idle float64) *vsTabbed {
		s := &vsSeries{}
		for i := 0; i < 30; i++ {
			s.Points = append(s.Points, vsPoint{T: int64(i), V: map[string]float64{"idle": idle}})
		}
		return &vsTabbed{Overall: s}
	}
	busy := &vsModel{CPU: cpu(5), Capture: &vsCapture{CPUs: 8, ReplThreads: 2}}
	if lvl, _, _ := vsThreadsRunning(busy, 30); lvl != vsWarn {
		t.Errorf("28 net running on 8 busy CPUs is saturation, got %q", lvl)
	}
	waiting := &vsModel{CPU: cpu(95), Capture: &vsCapture{CPUs: 8}}
	if lvl, f, _ := vsThreadsRunning(waiting, 20); lvl != vsWarn || f == "" {
		t.Errorf("20 running on 8 idle CPUs is waiting, got %q", lvl)
	}
	repl := &vsModel{CPU: cpu(95), Capture: &vsCapture{CPUs: 8, ReplThreads: 6}}
	if lvl, _, _ := vsThreadsRunning(repl, 9); lvl != "" {
		t.Errorf("9 running of which 6 are replication threads is nothing, got %q", lvl)
	}
}
