package main

import (
	"strings"
	"testing"
	"time"
)

// The tracer and the metrics both notice a long pass: one snapshot is taken for it. Here each try
// ends at the attach, which leaves a line in the log to count.
func TestOpdSnapAutoOnce(t *testing.T) {
	s := (&App{}).opdSessionFor("live:0/auto", k3dDebugTarget{})
	tries := func() (n int) {
		s.submu.Lock()
		defer s.submu.Unlock()
		for _, l := range s.log {
			if strings.Contains(l.Text, "automatic snapshot") {
				n++
			}
		}
		return n
	}
	began := time.Now().Add(-30 * time.Second)
	s.autoSnapNow("p1", began, "the pass ran longer than 30 s")
	s.autoSnapNow("q:pxc:1", began, "a pass runs for 30 s")
	if n := tries(); n != 1 {
		t.Errorf("%d for one pass", n)
	}
	time.Sleep(2 * time.Millisecond)
	s.autoSnapNow("p2", time.Now(), "the next pass")
	if n := tries(); n != 2 {
		t.Errorf("%d for two passes", n)
	}
}
