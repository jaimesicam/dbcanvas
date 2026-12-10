package core

import (
	"testing"
	"time"
)

func TestSelfLoad(t *testing.T) {
	var s selfLoad
	now := time.Unix(1000, 0)
	busy := Point{SimCPU: 0.95}
	for i := 0; i < 4; i++ {
		if _, text := s.update(busy, now.Add(time.Duration(i)*time.Second)); text != "" {
			t.Fatalf("warned after %d s: %s", i, text)
		}
	}
	lvl, text := s.update(busy, now.Add(5*time.Second))
	if lvl != "warn" || text == "" {
		t.Fatalf("no warning after 5 s busy")
	}
	if _, text := s.update(busy, now.Add(6*time.Second)); text != "" {
		t.Fatalf("warned twice")
	}
	if lvl, _ := s.update(Point{SimCPU: 0.2}, now.Add(7*time.Second)); lvl != "ok" {
		t.Fatalf("no all-clear")
	}
	// Late arrivals with nothing queued are the sim's; with a queue they are the pool's.
	if !selfBusy(Point{Off: 100, SLag: 50}) || selfBusy(Point{Off: 100, SLag: 50, Queue: 10}) {
		t.Error("schedule lag rule")
	}
	if v := s.sample(time.Now()); v < -1 || v > 64 {
		t.Errorf("sample %v", v)
	}
}
