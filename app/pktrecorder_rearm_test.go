package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// pktTestSlices cuts the lab's login capture into n slice files of two seconds each,
// starting at t0, at record boundaries; some may hold no record (a quiet node). It
// returns the slices and how many records each holds.
func pktTestSlices(t *testing.T, t0 int64, n int) ([]pktRingSliceData, []int) {
	t.Helper()
	whole := pktLabFile(t, "login-server-ps-01.cap")
	hdr, recs := whole[:24], whole[24:]
	var bounds []int
	for off := 0; off < len(recs); {
		bounds = append(bounds, off)
		l := int(uint32(recs[off+8]) | uint32(recs[off+9])<<8 | uint32(recs[off+10])<<16 | uint32(recs[off+11])<<24)
		off += 16 + l
	}
	bounds = append(bounds, len(recs))
	nrec := len(bounds) - 1
	out := make([]pktRingSliceData, n)
	counts := make([]int, n)
	for i := 0; i < n; i++ {
		a, b := i*nrec/n, (i+1)*nrec/n
		out[i] = pktRingSliceData{TS: t0 + int64(i)*pktRingSlice, Data: append(append([]byte{}, hdr...), recs[bounds[a]:bounds[b]]...)}
		counts[i] = b - a
	}
	return out, counts
}

func pktTestRecCapture(ring pktRing, triggers []pktTrigger) *pktCapture {
	c := &pktCapture{ID: "rec", mu: &sync.Mutex{}, Start: time.Unix(1000, 0).UTC().Format(time.RFC3339), Wanted: 600,
		Taps: []*pktTap{{ID: "t1", Label: "ps-01", NodeID: "n1", StackID: 7, Engine: pktEngineMySQL, containerID: "c1"}}}
	c.ring, c.triggers = &ring, triggers
	c.Recorder = &pktRecorderInfo{Ring: ring, Triggers: triggers, State: "armed"}
	return c
}

// pktFakeRuns replaces the Query Runner with one run whose events the test sends.
func pktFakeRuns(t *testing.T) chan qrRunEvent {
	ch := make(chan qrRunEvent, 16)
	old := pktQueryRunWatch
	pktQueryRunWatch = func(id string) (<-chan qrRunEvent, func(), error) {
		switch id {
		case "r1":
			return ch, func() {}, nil
		case "done":
			return nil, nil, fmt.Errorf("Query Runner run done has already finished")
		}
		return nil, nil, fmt.Errorf("Query Runner run %s was not found", id)
	}
	t.Cleanup(func() { pktQueryRunWatch = old })
	return ch
}

// Re-arm: each hit keeps [hit-seconds, hit+afterS] as a segment, the recorder rolls on,
// and at maxHits the capture is the segments joined, gaps between them.
func TestPktRecorderRearmSegments(t *testing.T) {
	runs := pktFakeRuns(t)
	slices, counts := pktTestSlices(t, 1000, 40) // 1000, 1002 … 1078
	c := pktTestRecCapture(pktRing{Seconds: 5, AfterS: 3, Rearm: true, MaxHits: 2}, []pktTrigger{{Kind: pktTrigQueryRun, RunID: "r1"}})
	a := &App{}
	ctx := context.Background()
	if err := a.pktRecorderStart(ctx, c); err != nil {
		t.Fatal(err)
	}
	a.pktRecorderArm(ctx, c)
	tap := c.Taps[0]
	ended := false
	at := func(s float64) time.Time { return time.Unix(0, int64(s*1e9)) }
	// One poll a slice: at now, the slice that started two seconds earlier is closed.
	next := 0
	var now float64
	for now = 1002; now <= 1078 && !ended; now += pktRingSlice {
		got := map[string][]pktRingSliceData{}
		for next < len(slices) && float64(slices[next].TS+pktRingSlice) <= now {
			got["t1"] = append(got["t1"], slices[next])
			next++
		}
		if c.ringStep(now, got) {
			ended = true
			break
		}
		switch now {
		case 1012:
			runs <- qrRunEvent{Kind: "card-error", What: "hot-row first error: Deadlock found", At: at(1011)}
		case 1016:
			runs <- qrRunEvent{Kind: "evidence", What: "during the first window: not a hit", At: at(1013)}
		case 1022:
			runs <- qrRunEvent{Kind: "evidence", What: "inside the first segment: not a hit", At: at(1013.5)}
		case 1030:
			runs <- qrRunEvent{Kind: "evidence", What: "Innodb_row_lock_current_waits > 3", At: at(1030)}
		}
		if h := a.ringCheck(ctx, c, now); h != nil {
			if c.ringFire(*h, now) {
				ended = true
			}
		}
		if now == 1014 && c.Recorder.State != "triggered" {
			t.Fatalf("at 1014 the recorder is %s", c.Recorder.State)
		}
		if now == 1020 && c.Recorder.State != "armed" {
			t.Fatalf("at 1020 the first segment is closed and the recorder re-armed: %s", c.Recorder.State)
		}
	}
	if !ended || now != 1034 {
		t.Fatalf("the recording ends at the second hit's window end (1033): ended %v at %v", ended, now)
	}
	rec := c.Recorder
	if len(rec.Hits) != 2 || rec.Hit == nil || rec.Hit.TS != 1011 || rec.Ended != "hits" {
		t.Fatalf("hits %+v first %+v ended %q", rec.Hits, rec.Hit, rec.Ended)
	}
	if h := rec.Hits[0]; h.From != 1006 || h.To != 1014 || !strings.Contains(h.What, "card error: hot-row first error") {
		t.Errorf("first hit %+v", h)
	}
	if h := rec.Hits[1]; h.From != 1025 || h.To != 1033 || !strings.Contains(h.What, "evidence trigger: Innodb_row_lock") {
		t.Errorf("second hit %+v", h)
	}
	// The rest of what the node has comes with the finish.
	buf := c.ringFinishTap(tap, slices[next:], 1036)
	if rec.State != "done" || rec.Ended != "hits" {
		t.Errorf("state %s ended %s", rec.State, rec.Ended)
	}
	// Segment 1: the slices 1006…1014 (1004 ends at 1006, before the window); segment 2:
	// 1024…1032.
	want := 0
	for i, s := range slices {
		if (s.TS >= 1006 && s.TS <= 1014) || (s.TS >= 1024 && s.TS <= 1032) {
			want += counts[i]
		}
	}
	d, err := pktDecode(buf, pktDecodeOpts{ServerPort: 3306, Engine: "mysql"})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Packets) != want || want == 0 {
		t.Errorf("joined segments hold %d frames, want %d", len(d.Packets), want)
	}
	segs := c.recRun.segs["t1"]
	if len(segs) != 10 || segs[0].TS != 1006 || segs[4].TS != 1014 || segs[5].TS != 1024 || segs[9].TS != 1032 {
		var ts []int64
		for _, s := range segs {
			ts = append(ts, s.TS)
		}
		t.Errorf("segments %v", ts)
	}
}

// Frames already kept in a segment do not fire again once re-armed; a frame after it does.
func TestPktRecorderRearmFrames(t *testing.T) {
	d, err := pktDecode(pktLabFile(t, "login-server-ps-01.cap"), pktDecodeOpts{ServerPort: 3306, Engine: "mysql"})
	if err != nil {
		t.Fatal(err)
	}
	trig := []pktTrigger{{Kind: pktTrigError, Proto: "ldap", Code: "49"}}
	h := pktCheckTriggers(d, trig, map[string]bool{})
	if h == nil {
		t.Fatal("LDAP 49 does not fire")
	}
	if again := pktCheckTriggersSince(d, trig, map[string]bool{}, h.TS); again != nil {
		t.Errorf("a frame inside a kept segment fires: %+v", again)
	}
	if again := pktCheckTriggersSince(d, trig, map[string]bool{}, h.TS-0.000001); again == nil {
		t.Errorf("a frame after the segment does not fire")
	}
}

// The memory bound: segments count toward pktRingMaxBytes per tap, and past it the
// recording stops with a reason.
func TestPktRecorderRearmMemory(t *testing.T) {
	runs := pktFakeRuns(t)
	slices, _ := pktTestSlices(t, 1000, 40)
	old := pktRingMaxBytes
	t.Cleanup(func() { pktRingMaxBytes = old })
	total := 0
	for _, s := range slices[3:8] {
		total += len(s.Data)
	}
	pktRingMaxBytes = total + total/2 // one window fits, two do not
	c := pktTestRecCapture(pktRing{Seconds: 5, AfterS: 3, Rearm: true, MaxHits: 5}, []pktTrigger{{Kind: pktTrigQueryRun, RunID: "r1"}})
	a := &App{}
	ctx := context.Background()
	a.pktRecorderStart(ctx, c)
	a.pktRecorderArm(ctx, c)
	next, ended := 0, false
	var now float64
	for now = 1002; now <= 1078; now += pktRingSlice {
		got := map[string][]pktRingSliceData{}
		for next < len(slices) && float64(slices[next].TS+pktRingSlice) <= now {
			got["t1"] = append(got["t1"], slices[next])
			next++
		}
		if c.ringStep(now, got) {
			ended = true
			break
		}
		if now == 1012 || now == 1030 {
			runs <- qrRunEvent{Kind: "evidence", What: "x", At: time.Unix(int64(now)-1, 0)}
		}
		if h := a.ringCheck(ctx, c, now); h != nil {
			c.ringFire(*h, now)
		}
	}
	if !ended || c.Recorder.Ended != "memory" || !strings.Contains(c.Recorder.EndNote, "ps-01") {
		t.Fatalf("ended %v at %v: %q %q", ended, now, c.Recorder.Ended, c.Recorder.EndNote)
	}
	if len(c.Recorder.Hits) != 2 {
		t.Errorf("hits %d", len(c.Recorder.Hits))
	}
	buf := c.ringFinishTap(c.Taps[0], slices[next:], now)
	if len(buf) == 0 || len(buf) > pktRingMaxBytes+24 {
		t.Errorf("kept %d bytes over a bound of %d", len(buf), pktRingMaxBytes)
	}
	if c.Recorder.Ended != "memory" || c.Recorder.State != "done" {
		t.Errorf("the reason is kept: %+v", c.Recorder)
	}
}

// The log trigger: lines read since the last poll, matched by the pattern; the hit is
// the line (at most 160 characters), at the line's own time, on the node's tap.
func TestPktRecorderLogTrigger(t *testing.T) {
	var mu sync.Mutex
	var queue [][]string
	calls := 0
	old := pktLogFollow
	pktLogFollow = func(ctx context.Context, a *App, containerID, engine string, cur *pktLogCursor) ([]string, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if containerID != "c1" || engine != pktEngineMySQL {
			return nil, fmt.Errorf("read the wrong node: %s %s", containerID, engine)
		}
		if cur.Off < 0 { // the first read starts at the end
			cur.Off = 100
			return nil, nil
		}
		if len(queue) == 0 {
			return nil, nil
		}
		l := queue[0]
		queue = queue[1:]
		return l, nil
	}
	t.Cleanup(func() { pktLogFollow = old })

	trig := []pktTrigger{{Kind: pktTrigLog, Node: &pktNodeRef{StackID: 7, NodeID: "n1"}, Pattern: `Aborted connection|Too many`}}
	c := pktTestRecCapture(pktRing{Seconds: 10}, trig)
	a := &App{}
	ctx := context.Background()
	if err := a.pktRecorderStart(ctx, c); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("the log is read once at start, from its end: %d", calls)
	}
	now := float64(time.Date(2026, 12, 19, 10, 0, 5, 0, time.UTC).Unix())
	long := strings.Repeat("é", 200)
	queue = [][]string{
		{"2026-12-19T10:00:01.000000Z 0 [Note] [MY-010000] [Server] nothing to see"},
		{"2026-12-19T10:00:02.500000Z 12 [Note] [MY-010914] [Server] Aborted connection 12 to db: 'x' user: 'u' host: 'h' (Got an error reading communication packets) " + long},
	}
	if h := a.ringCheck(ctx, c, now); h != nil {
		t.Fatalf("a line that does not match fires: %+v", h)
	}
	h := a.ringCheck(ctx, c, now)
	if h == nil {
		t.Fatal("the matching line does not fire")
	}
	if h.Tap != "t1" || h.Trigger != 0 || h.TS != now-2.5 {
		t.Errorf("hit %+v (want ts %v)", h, now-2.5)
	}
	if !strings.HasPrefix(h.What, "ps-01 log: 2026-12-19T10:00:02.500000Z 12 [Note]") || !strings.HasSuffix(h.What, "…") ||
		len([]rune(strings.TrimPrefix(h.What, "ps-01 log: "))) != 161 {
		t.Errorf("what %q", h.What)
	}
	// A line without a time it can read fires at now.
	queue = [][]string{{"Too many connections"}}
	if h := a.ringCheck(ctx, c, now); h == nil || h.TS != now {
		t.Errorf("untimed line: %+v", h)
	}
	// Triggered: lines are read (the cursor moves) but do not fire.
	c.ringFire(pktRecorderHit{TS: now}, now)
	queue = [][]string{{"Too many connections"}}
	if h := a.ringCheck(ctx, c, now); h != nil || len(queue) != 0 {
		t.Errorf("a triggered recorder fires again, or does not read on: %+v", h)
	}

	// At start: the node must be tapped, and have a log.
	bad := pktTestRecCapture(pktRing{Seconds: 10}, []pktTrigger{{Kind: pktTrigLog, Node: &pktNodeRef{NodeID: "n9"}, Pattern: "x"}})
	if err := a.pktRecorderStart(ctx, bad); err == nil || !strings.Contains(err.Error(), "not one of them") {
		t.Errorf("an untapped node: %v", err)
	}
	bad = pktTestRecCapture(pktRing{Seconds: 10}, []pktTrigger{{Kind: pktTrigLog, Node: &pktNodeRef{NodeID: "n1"}, Pattern: "x"}})
	bad.Taps[0].Engine = ""
	if err := a.pktRecorderStart(ctx, bad); err == nil || !strings.Contains(err.Error(), "no server log") {
		t.Errorf("a node without a database: %v", err)
	}
}

// What the follow script prints is parsed into whole lines and a cursor.
func TestPktLogFollowParse(t *testing.T) {
	cur := pktLogCursor{Off: -1}
	if l := pktLogFollowParse("PATH=/var/log/mysqld.log\nINO=42\nOFF=900\n--\n", &cur); l != nil || cur.Off != 900 || cur.Ino != "42" {
		t.Fatalf("first read: %v %+v", l, cur)
	}
	l := pktLogFollowParse("PATH=/var/log/mysqld.log\nINO=42\nOFF=900\n--\nline one\nline two\nhalf a li", &cur)
	if len(l) != 2 || l[1] != "line two" || cur.Off != 900+int64(len("line one\nline two\n")) {
		t.Errorf("lines %q cursor %+v", l, cur)
	}
	// The journal: the cursor line moves the cursor; the first read is only a cursor.
	j := pktLogCursor{Off: -1}
	if l := pktLogFollowParse("PATH=journal:valkey\n--\nDec 19 10:00:00 h valkey[1]: old\n-- cursor: s=abc\n", &j); l != nil || j.Journal != "s=abc" {
		t.Errorf("journal first read: %v %+v", l, j)
	}
	l = pktLogFollowParse("PATH=journal:valkey\n--\nDec 19 10:00:01 h valkey[1]: new\n-- cursor: s=def\n", &j)
	if len(l) != 1 || !strings.HasSuffix(l[0], "new") || j.Journal != "s=def" {
		t.Errorf("journal: %v %+v", l, j)
	}
}

// The queryrun trigger: refused at start for a run that is unknown or finished; the
// run's events reach the recorder through qrPktNotify.
func TestPktRecorderQueryRunTrigger(t *testing.T) {
	pktFakeRuns(t)
	a := &App{}
	ctx := context.Background()
	for id, want := range map[string]string{"done": "already finished", "nope": "not found"} {
		c := pktTestRecCapture(pktRing{Seconds: 10}, []pktTrigger{{Kind: pktTrigQueryRun, RunID: id}})
		if err := a.pktRecorderStart(ctx, c); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("run %s: %v", id, err)
		}
	}

	// The real subscription, on a run registered as the Query Runner registers one.
	if _, _, err := qrWatchRun("pkt-test-missing"); err == nil {
		t.Errorf("a missing run is watched")
	}
	fin := &qrRun{id: "pkt-test-fin", phase: "finished"}
	qrRegister(fin)
	if _, _, err := qrWatchRun(fin.id); err == nil || !strings.Contains(err.Error(), "already finished") {
		t.Errorf("a finished run: %v", err)
	}
	run := &qrRun{id: "pkt-test-run", phase: "running"}
	qrRegister(run)
	ch, cancel, err := qrWatchRun(run.id)
	if err != nil {
		t.Fatal(err)
	}
	old := pktQueryRunWatch
	pktQueryRunWatch = qrWatchRun
	defer func() { pktQueryRunWatch = old }()
	c := pktTestRecCapture(pktRing{Seconds: 10}, []pktTrigger{{Kind: pktTrigQueryRun, RunID: run.id}})
	if err := a.pktRecorderStart(ctx, c); err != nil {
		t.Fatal(err)
	}
	cctx, ccancel := context.WithCancel(ctx)
	a.pktRecorderArm(cctx, c)
	qrPktNotify(run.id, "card-error", "hot-row first error: Lock wait timeout exceeded")
	if ev := <-ch; ev.Kind != "card-error" {
		t.Errorf("event %+v", ev)
	}
	cancel()
	h := a.ringCheck(ctx, c, pktNow())
	if h == nil || h.What != "Query Runner card error: hot-row first error: Lock wait timeout exceeded" || h.Tap != "" {
		t.Fatalf("hit %+v", h)
	}
	qrPktNotify(run.id, "finished", "done")
	a.ringCheck(ctx, c, pktNow())
	if len(c.Recorder.Notes) != 1 || !strings.Contains(c.Recorder.Notes[0], "finished (done)") {
		t.Errorf("notes %v", c.Recorder.Notes)
	}
	ccancel()
	time.Sleep(20 * time.Millisecond)
	qrPktWatchers.Lock()
	left := len(qrPktWatchers.m[run.id])
	qrPktWatchers.Unlock()
	if left != 0 {
		t.Errorf("%d watchers left after the run finished", left)
	}
}

func TestPktRecorderValidateRearm(t *testing.T) {
	trig := []pktTrigger{{Kind: pktTrigTCP, Event: "reset"}}
	for _, c := range []struct {
		ring pktRing
		want string
	}{
		{pktRing{Seconds: 30, Rearm: true}, "re-arming needs maxHits"},
		{pktRing{Seconds: 30, Rearm: true, MaxHits: 101}, "maxHits is 0 to 100"},
		{pktRing{Seconds: 30, Rearm: true, MaxHits: 100}, ""},
		{pktRing{Seconds: 30, MaxHits: 0}, ""},
	} {
		err := pktValidateRecorder(&c.ring, trig)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: %v", c.ring, err)
		}
	}
	for _, tr := range []pktTrigger{
		{Kind: pktTrigLog, Pattern: "x"},
		{Kind: pktTrigLog, Pattern: "(", Node: &pktNodeRef{NodeID: "n"}},
		{Kind: pktTrigLog, Pattern: strings.Repeat("a", 501), Node: &pktNodeRef{NodeID: "n"}},
		{Kind: pktTrigQueryRun},
	} {
		if err := pktValidateRecorder(&pktRing{Seconds: 30}, []pktTrigger{tr}); err == nil {
			t.Errorf("%+v is accepted", tr)
		}
	}
	if (&pktRing{Rearm: true, MaxHits: 4}).maxHits() != 4 || (&pktRing{MaxHits: 4}).maxHits() != 1 {
		t.Errorf("maxHits")
	}
}
