package main

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

type hrMemSink struct{ n int64 }

func (s *hrMemSink) emit(*scnTable, scnRow) error { s.n++; return nil }
func (s *hrMemSink) endUnit() error               { return nil }
func (s *hrMemSink) flush() error                 { return nil }

// Peak heap while hr generates at SCALE, rows discarded.
func TestHRMemory(t *testing.T) {
	sc, _ := strconv.ParseFloat(os.Getenv("HRSCALE"), 64)
	if sc == 0 {
		t.Skip("HRSCALE not set")
	}
	d, _ := scenarioByName("hr")
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop := make(chan bool)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	s := &hrMemSink{}
	g := newScnGen(d, 3, time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC), sc, s, context.Background())
	start := time.Now()
	if err := g.run(); err != nil {
		t.Fatal(err)
	}
	close(stop)
	t.Logf("scale %v: %d rows in %v, peak heap above start %d MiB", sc, s.n, time.Since(start).Round(time.Millisecond), (int64(peak.Load())-int64(base.HeapAlloc))>>20)
}
