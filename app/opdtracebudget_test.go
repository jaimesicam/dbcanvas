package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpdTraceBudget(t *testing.T) {
	b := newOpdBudget()
	b.SetMax(0.02)
	n := map[string]uint64{}
	counts := func() map[string]uint64 {
		out := map[string]uint64{}
		for k, v := range n {
			out[k] = v
		}
		return out
	}
	now := time.Unix(1000, 0)
	// Twenty 0.5 ms hits a second are 1 %: under the limit for as long as it lasts.
	for i := 0; i < 20*400; i++ {
		now = now.Add(50 * time.Millisecond)
		n["fn:a.Reconcile"]++
		if off, _ := b.Hit(now, 500*time.Microsecond, counts); off != nil {
			t.Fatalf("tripped at 1 %% after %d hits", i)
		}
	}
	if s := b.Share(now); s < 0.009 || s > 0.011 {
		t.Errorf("share %v, want about 0.01", s)
	}
	// Then one marker becomes hot.
	var off []string
	var says string
	n["fn:sigs.k8s.io/controller-runtime/pkg/client.(*client).Get"] = 1
	for i := 0; i < 20000 && off == nil; i++ {
		now = now.Add(3 * time.Millisecond)
		id := "fn:sigs.k8s.io/controller-runtime/pkg/client.(*client).Get@return"
		if i%10 == 0 {
			id = "fn:a.Reconcile"
		}
		n[id]++
		off, says = b.Hit(now, 500*time.Microsecond, counts)
	}
	if len(off) != 2 || !strings.Contains(off[0], "Get") || off[1] != strings.TrimSuffix(off[0], "@return") {
		t.Fatalf("off = %v, want only the hot function, entry and return", off)
	}
	if !strings.Contains(says, "The marker on API reads (Get), reached most often, was switched off") || !strings.Contains(says, "limit is 2 % of its time") {
		t.Errorf("says %q", says)
	}
	if s := b.Share(now); s != 0 {
		t.Errorf("share after a trip %v: it must start again, or it trips on every hit", s)
	}
	// Over the five minutes it was no more than the limit: it comes back after the shortest time.
	if d := b.Back(); d != time.Minute {
		t.Errorf("it comes back after %v", d)
	}
	// The rate alone trips too.
	b.SetMax(1)
	off = nil
	for i := 0; i < 9000 && off == nil; i++ {
		now = now.Add(500 * time.Microsecond)
		n["src:pkg/hot.go:12"]++
		off, says = b.Hit(now, 10*time.Microsecond, counts)
	}
	if len(off) != 1 || off[0] != "src:pkg/hot.go:12" || !strings.Contains(says, "times a second") {
		t.Errorf("rate: off %v, says %q", off, says)
	}
	// PostgreSQL's pass as it was measured: 80 patches at 5.6 ms and 500 cheap hits in four seconds.
	b = newOpdBudget()
	b.SetMax(0.02)
	for i := 0; i < 580; i++ {
		now = now.Add(7 * time.Millisecond)
		n["x"]++
		d := 300 * time.Microsecond
		if i%7 == 0 {
			d = 5600 * time.Microsecond
		}
		if off, says := b.Hit(now, d, counts); off != nil {
			t.Fatalf("tripped on one pass, after %d hits: %s", i, says)
		}
	}
}

// A change that rolls through a PostgreSQL cluster of three, measured through the relay of macOS with
// its limit of 14 %: 3500 hits of 4.9 ms in 40 seconds. Twice in five minutes it may.
func TestOpdTraceBudgetBurst(t *testing.T) {
	b := newOpdBudget()
	b.SetMax(0.14)
	now := time.Unix(1000, 0)
	n := map[string]uint64{}
	burst := func() (off []string) {
		for i := 0; i < 3500 && off == nil; i++ {
			now = now.Add(11 * time.Millisecond)
			n["x"]++
			off, _ = b.Hit(now, 4900*time.Microsecond, func() map[string]uint64 { return map[string]uint64{"x": n["x"]} })
		}
		return off
	}
	if off := append(burst(), burst()...); off != nil {
		t.Fatal("switched off during a change")
	}
	if burst() == nil {
		t.Fatal("three in two minutes are too much")
	}
	if d := b.Back(); d < 2*time.Minute || d > 5*time.Minute {
		t.Errorf("it comes back after %v", d)
	}
}

// The way to Delve and back is part of what a marker costs, so the limit is made for the way.
func TestOpdTraceBudgetFor(t *testing.T) {
	for way, want := range map[time.Duration]float64{0: 0.1, 200 * time.Microsecond: 0.1, 1200 * time.Microsecond: 0.12, 3200 * time.Microsecond: 0.16, 30 * time.Millisecond: 0.2} {
		if got := opdBudgetFor(way); got != want {
			t.Errorf("%v: %v, want %v", way, got, want)
		}
	}
	for id, want := range map[string]string{
		"fn:go.mongodb.org/mongo-driver/v2/x/mongo/driver/operation.(*Command).Execute@return": "the marker on MongoDB commands",
		"fn:sigs.k8s.io/controller-runtime/pkg/handler.TypedFuncs.Update":                      "the markers that say why a pass ran",
		"src:pkg/hot.go:12": "hot.go:12",
	} {
		if got := opdMarkerWords(id); !strings.HasSuffix(got, want) {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
}

// The session counts its hits under its own lock and asks for the share under it as well.
func TestOpdTraceBudgetLocks(t *testing.T) {
	b := newOpdBudget()
	var mu sync.Mutex
	counts := func() map[string]uint64 {
		mu.Lock()
		defer mu.Unlock()
		return map[string]uint64{"x": 1}
	}
	done := make(chan bool)
	go func() {
		for i := 0; i < 20000; i++ {
			mu.Lock()
			b.Share(time.Now())
			mu.Unlock()
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 20000; i++ {
			b.Hit(time.Now(), time.Nanosecond, counts)
		}
		done <- true
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("the budget and the session wait for each other")
		}
	}
}

func TestOpdTraceFloor(t *testing.T) {
	var f opdFloor
	for i := 0; i < 39; i++ {
		f.add(3 * time.Millisecond)
	}
	if c := f.cost(time.Millisecond); c != time.Millisecond {
		t.Errorf("too few to tell, and it says %v", c)
	}
	// As it was seen on a PSMDB operator: most steps are the floor, a few take their time.
	for i := 0; i < 400; i++ {
		d := time.Duration(2825+i%7*100) * time.Microsecond
		if i%9 == 0 {
			d = 40 * time.Millisecond
		} else if i%100 == 1 {
			d = 200 * time.Microsecond
		}
		f.add(d)
	}
	if c := f.cost(time.Millisecond); c < 2800*time.Microsecond || c > 2950*time.Microsecond {
		t.Errorf("the floor is %v", c)
	}
}
