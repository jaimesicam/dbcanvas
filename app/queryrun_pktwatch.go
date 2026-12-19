package main

// queryrun_pktwatch.go — what the Packets flight recorder hears of a Query Runner run.
//
// A recorder with a queryrun trigger (pkttrigger.go) fires when the run's evidence trigger
// fires or one of its cards sees its first error. The run tells its watchers here, from the
// places that already react to those moments (queryrun_engine.go's exec, and the evidence
// collector's triggers in queryrun_evidence.go); a watcher is a buffered channel, and a
// send never waits: a recorder that is not reading misses an event rather than stalling a
// card.

import (
	"fmt"
	"sync"
	"time"
)

// qrRunEvent is one moment of a run a recorder may fire on.
type qrRunEvent struct {
	Kind string    // evidence | card-error | finished
	What string    // in words: "hot-row first error", "Lock_wait > 3"
	At   time.Time // when it happened
}

var qrPktWatchers = struct {
	sync.Mutex
	m map[string][]chan qrRunEvent
}{m: map[string][]chan qrRunEvent{}}

// qrWatchRun subscribes to a run that is still going. It refuses a run that is not in
// memory or has finished: a recorder waiting on it would wait for nothing.
func qrWatchRun(runID string) (<-chan qrRunEvent, func(), error) {
	run := qrGet(runID)
	if run == nil {
		return nil, nil, fmt.Errorf("Query Runner run %s was not found (it may have been forgotten; only the last 50 are kept)", runID)
	}
	if !run.isRunning() {
		return nil, nil, fmt.Errorf("Query Runner run %s has already finished", runID)
	}
	ch := make(chan qrRunEvent, 32)
	qrPktWatchers.Lock()
	qrPktWatchers.m[runID] = append(qrPktWatchers.m[runID], ch)
	qrPktWatchers.Unlock()
	cancel := func() {
		qrPktWatchers.Lock()
		defer qrPktWatchers.Unlock()
		list := qrPktWatchers.m[runID]
		for i, c := range list {
			if c == ch {
				qrPktWatchers.m[runID] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
		if len(qrPktWatchers.m[runID]) == 0 {
			delete(qrPktWatchers.m, runID)
		}
	}
	return ch, cancel, nil
}

// qrPktNotify tells a run's watchers of an event. "finished" is the last: the watchers
// are forgotten after it.
func qrPktNotify(runID, kind, what string) {
	qrPktWatchers.Lock()
	defer qrPktWatchers.Unlock()
	list := qrPktWatchers.m[runID]
	if len(list) == 0 {
		return
	}
	ev := qrRunEvent{Kind: kind, What: what, At: time.Now()}
	for _, ch := range list {
		select {
		case ch <- ev:
		default:
		}
	}
	if kind == "finished" {
		delete(qrPktWatchers.m, runID)
	}
}
