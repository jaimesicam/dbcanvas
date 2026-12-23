package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The session against a real Delve, on a small program shaped like an operator (testdata/opdebug/toy).
// It needs dlv: DLV=/path/to/dlv, or dlv on the PATH; without one it is skipped.

// opdToyRun starts the toy under Delve and gives its address and its source.
var opdToyDlv *os.Process // the debugger of the toy started last

func opdToyRun(t *testing.T) (addr, src string) {
	t.Helper()
	dlv := os.Getenv("DLV")
	if dlv == "" {
		dlv, _ = exec.LookPath("dlv")
	}
	if dlv == "" {
		t.Skip("no dlv: set DLV to run the session against a real debugger")
	}
	dir := t.TempDir()
	t.Setenv("DB_PATH", filepath.Join(dir, "dbcanvas.db")) // its passes are kept beside it
	bin := filepath.Join(dir, "toy")
	src, _ = filepath.Abs("testdata/opdebug/toy")
	b := exec.Command("go", "build", "-gcflags=all=-N -l", "-o", bin, ".")
	b.Dir, b.Env = src, append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	if out, err := b.CombinedOutput(); err != nil {
		t.Fatalf("build the toy: %v\n%s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = l.Addr().String()
	l.Close()
	cmd := exec.Command(dlv, "exec", bin, "--headless", "--listen="+addr, "--api-version=2", "--accept-multiclient", "--continue", "--check-go-version=false")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	opdToyDlv = cmd.Process
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait(); exec.Command("pkill", "-f", bin).Run() })
	for i := 0; ; i++ {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			c.Close()
			break
		}
		if i > 100 {
			t.Fatal("dlv never listened")
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	return addr, src
}

func opdToy(t *testing.T) *opdSession {
	t.Helper()
	addr, src := opdToyRun(t)
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "x.db")) // its passes are kept there
	a := &App{}
	return opdToySession(t, a, src, addr)
}

func opdToySession(t *testing.T, a *App, src, addr string) *opdSession {
	t.Helper()
	s := a.opdSessionFor("live:1/toy", k3dDebugTarget{StackID: 1, FrameID: "toy", Operator: "toy", BuildDir: src, Status: "listening"})
	opdToyIs(s, addr)
	t.Cleanup(func() { opdToyEnd(s) })
	return s
}

// opdToyEnd leaves the toy, as when its stack is destroyed: nothing more of it is written.
func opdToyEnd(s *opdSession) {
	s.detach("the test ended", "")
	s.a.debugSessions.Delete(s.src)
	time.Sleep(100 * time.Millisecond)
}

// opdToyIs makes the toy the operator of a session.
func opdToyIs(s *opdSession, addr string) {
	s.ctls = []opdController{{Name: "toy", Label: "toy", Kind: "Toy", Reconcile: "ctl.(*R).Reconcile", Steps: []opdStep{{ID: "deploy", Func: "ctl.(*R).deploy"}}}}
	s.dial = func(ctx context.Context) (*dlvClient, error) { return dlvDial(ctx, (&net.Dialer{}).DialContext, addr) }
}

func opdUntil(t *testing.T, s *opdSession, what string, ok func(opdState) bool) opdState {
	t.Helper()
	for i := 0; i < 200; i++ {
		st := s.state()
		if ok(st) {
			return st
		}
		time.Sleep(25 * time.Millisecond)
	}
	st := s.state()
	t.Fatalf("waited 5 s for %s: status %s %s, stop %+v, markers %+v, log %+v", what, st.Status, st.Detail, st.Stop, st.Markers, s.log)
	return st
}

func isStopped(st opdState) bool { return st.Status == opdStopped && st.Stop != nil }

func TestOpdSessionLive(t *testing.T) {
	s := opdToy(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.setLevel(ctx, "step", "me"))
	if st := s.state(); st.Status != opdRunning {
		t.Fatalf("after attaching it is %s", st.Status)
	}
	if err := s.step(ctx, "me", "next"); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("stepping while it runs: %v", err)
	}

	// A stop for one object only, on the second hit.
	must(s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Func: "ctl.(*R).deploy", Object: "default/two", Hit: "== 2"}}))
	st := opdUntil(t, s, "the stop", isStopped)
	if st.Stop.Pass == nil || st.Stop.Pass.Object != "default/two" || st.Stop.Pass.Here != "deploy" || st.Stop.Pass.Controller != "toy" {
		t.Fatalf("this pass: %+v", st.Stop.Pass)
	}
	if st.Stop.Frames[0].File != "pkg/ctl/ctl.go" || !st.Stop.Frames[0].Own || st.ResumeAt == 0 {
		t.Fatalf("stop %+v resume %d", st.Stop.Frames[0], st.ResumeAt)
	}

	fv, err := s.values(ctx, 0)
	must(err)
	names := []string{}
	for _, v := range append(fv.args, fv.locals...) {
		names = append(names, v.Name)
	}
	if !strings.Contains(strings.Join(names, " "), "cr") {
		t.Fatalf("values: %v", names)
	}
	v, err := s.eval(ctx, "me", "cr.Spec.Size", 0)
	must(err)
	if v.Text != "3" {
		t.Fatalf("cr.Spec.Size = %+v", v)
	}
	if _, err := s.eval(ctx, "me", "cr.deploy()", 0); err == nil {
		t.Fatal("a call must be refused by default")
	}

	// Change and undo.
	_, err = s.set(ctx, "me", 0, 0, "cr.Spec.Size", "9")
	must(err)
	v, _ = s.eval(ctx, "me", "cr.Spec.Size", 0)
	if v.Text != "9" || !s.state().CanUndo {
		t.Fatalf("after set: %+v", v)
	}

	// The same marker set again, where it stands: Continue goes on to the next time all the same.
	must(s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Func: "ctl.(*R).deploy", Object: "default/two"}}))
	was := st.Stop
	in, err := s.eval(ctx, "me", "r.N", 0)
	must(err)
	must(s.step(ctx, "me", "continue"))
	st = opdUntil(t, s, "the marker again", func(x opdState) bool { return isStopped(x) && x.Stop.N > was.N })
	if now, _ := s.eval(ctx, "me", "r.N", 0); now.Text == in.Text {
		t.Fatalf("it stopped again without having moved: pass %s", now.Text)
	}

	// A text too, and back.
	_, err = s.set(ctx, "me", 0, 0, "cr.Name", `"other = one"`)
	must(err)
	if v, _ = s.eval(ctx, "me", "cr.Name", 0); v.Text != `"other = one"` {
		t.Fatalf("after setting a text: %+v", v)
	}
	if _, err = s.undo(ctx, "me"); err != nil {
		t.Fatal(err)
	}
	if v, _ = s.eval(ctx, "me", "cr.Name", 0); v.Text != `"two"` {
		t.Fatalf("after undoing it: %+v", v)
	}

	// Step over three lines, out of the function, and to a cursor.
	n := st.Stop.N
	line := st.Stop.Frames[0].Line
	must(s.step(ctx, "me", "next"))
	st = opdUntil(t, s, "a step", func(x opdState) bool { return isStopped(x) && x.Stop.N > n })
	if st.Stop.Reason != "step" || st.Stop.Frames[0].Line == line {
		t.Fatalf("step: %s line %d", st.Stop.Reason, st.Stop.Frames[0].Line)
	}
	n = st.Stop.N
	must(s.step(ctx, "me", "stepOut"))
	st = opdUntil(t, s, "the way out", func(x opdState) bool { return isStopped(x) && x.Stop.N > n })
	if !strings.HasSuffix(st.Stop.Frames[0].Name, ".Reconcile") {
		t.Fatalf("out is %s", st.Stop.Frames[0].Name)
	}
	t.Logf("returned by the step out: %+v", st.Stop.Returned)
	n = st.Stop.N
	must(s.toCursor(ctx, "me", "pkg/ctl/ctl.go", 30))
	st = opdUntil(t, s, "the cursor", func(x opdState) bool { return isStopped(x) && x.Stop.N > n })
	if st.Stop.Frames[0].Line != 30 || st.Stop.Pass.Object != "default/two" {
		t.Fatalf("cursor: line %d of %s", st.Stop.Frames[0].Line, st.Stop.Pass.Object)
	}
	n = st.Stop.N
	must(s.finishPass(ctx, "me", true))
	st = opdUntil(t, s, "the end of the pass", func(x opdState) bool { return isStopped(x) && x.Stop.N > n })
	if len(st.Stop.Returned) != 2 {
		t.Fatalf("the pass returned %+v", st.Stop.Returned)
	}

	// Stop on an error only.
	must(s.unmark(ctx, nil, true))
	s.mu.Lock()
	s.stopOnError = true
	s.mu.Unlock()
	must(s.rearm(ctx))
	n = st.Stop.N
	must(s.step(ctx, "me", "continue"))
	st = opdUntil(t, s, "an error", func(x opdState) bool { return isStopped(x) && x.Stop.N > n })
	if st.Stop.Reason != "error" {
		t.Fatalf("stopped for %s", st.Stop.Reason)
	}
	if len(st.Stop.Returned) != 2 || !strings.Contains(st.Stop.Returned[1].Text, "every seventh") {
		t.Fatalf("the error it returned: %+v", st.Stop.Returned)
	}
	v, err = s.eval(ctx, "me", "r.N % 7", 0)
	must(err)
	if v.Text != "0" {
		t.Fatalf("it stopped at pass %s of seven", v.Text)
	}
	s.mu.Lock()
	s.stopOnError = false
	s.mu.Unlock()
	must(s.rearm(ctx))

	// The idle guard lets it run again by itself; more time puts that off.
	s.setIdle(1)
	s.more(time.Second)
	if left := time.Until(time.UnixMilli(s.state().ResumeAt)); left < 1500*time.Millisecond {
		t.Fatalf("one more second left %s", left)
	}
	opdUntil(t, s, "the idle resume", func(x opdState) bool { return x.Status == opdRunning })
	s.setIdle(300)

	// Pause while it runs, then on.
	must(s.step(ctx, "me", "pause"))
	st = opdUntil(t, s, "the pause", isStopped)
	if st.Stop.Reason != "pause" || len(st.Stop.Frames) == 0 {
		t.Fatalf("pause: %+v", st.Stop)
	}
	must(s.step(ctx, "me", "continue"))

	// A snapshot leaves it running.
	sn, err := s.snapshot(ctx, "me", "")
	must(err)
	if s.state().Status != opdRunning || sn.PausedUS <= 0 {
		t.Fatalf("after a snapshot: %s, paused %d", s.state().Status, sn.PausedUS)
	}

	// Leaving while stopped clears everything and lets it run.
	must(s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", File: "pkg/ctl/ctl.go", Line: 41}}))
	st = opdUntil(t, s, "a stop by line", isStopped)
	if m := st.Markers[len(st.Markers)-1]; !m.Verified || m.AtLine != 42 {
		t.Fatalf("a line without a statement: %+v", m)
	}
	s.detach("the test", "me")
	c, err := s.dial(ctx)
	must(err)
	defer c.Close()
	ds, err := c.state(ctx)
	must(err)
	for i := 0; i < 40 && !ds.Running; i++ { // Delve may not have come to the last command yet
		time.Sleep(25 * time.Millisecond)
		ds, _ = c.state(ctx)
		t.Logf("still stopped %d", i)
	}
	if !ds.Running {
		t.Fatalf("it was left stopped: %+v", ds)
	}
	c.command(ctx, "halt", nil)
	bps, _ := c.listBreakpoints(ctx)
	for _, b := range bps {
		if b.ID > 0 {
			t.Fatalf("a breakpoint was left behind: %+v", b)
		}
	}
	go c.command(ctx, "continue", nil)
	time.Sleep(50 * time.Millisecond)
	if s.state().Saved != 1 {
		t.Fatalf("saved %d", s.state().Saved)
	}
	// And the next attach arms them again.
	must(s.setLevel(ctx, "step", "me"))
	opdUntil(t, s, "the armed marker", isStopped)
	fmt.Println("stops", s.state().StoppedMs)
}

func TestOpdWatchValueLive(t *testing.T) {
	s := opdToy(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.setLevel(ctx, "step", "me"))
	must(s.setMarkers(ctx, "me", []opdMarker{{Kind: "once", File: "pkg/ctl/ctl.go", Line: 45}}))
	st := opdUntil(t, s, "the loop", isStopped)
	in := 0
	if err := s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Watch: "cr.Spec", Frame: &in}}); err == nil || !strings.Contains(err.Error(), "8 bytes") {
		t.Fatalf("a whole struct: %v", err)
	}
	if len(s.state().Markers) != 0 {
		t.Fatalf("a watch that could not be set stays: %+v", s.state().Markers)
	}
	must(s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Watch: "sum", Frame: &in}}))
	for _, want := range []string{"sum was 0, is 3", "sum was 3, is 7", "the function that holds sum returned, so it is not watched any more"} {
		n := st.Stop.N
		must(s.step(ctx, "me", "continue"))
		st = opdUntil(t, s, want, func(x opdState) bool { return isStopped(x) && x.Stop.N > n })
		if st.Stop.Reason != "watch" || st.Stop.Detail != want {
			t.Fatalf("stopped for %s: %s, not %s", st.Stop.Reason, st.Stop.Detail, want)
		}
	}
	if len(st.Markers) != 0 {
		t.Fatalf("the watch is still listed: %+v", st.Markers)
	}
	s.step(ctx, "me", "continue")
}

// Delve outlives the program it runs, so an operator that ended has to be started by the session.
func TestOpdEndedLive(t *testing.T) {
	s := opdToy(t)
	ctx := context.Background()
	if err := s.setLevel(ctx, "step", "me"); err != nil {
		t.Fatal(err)
	}
	var of struct{ Pid int }
	s.with(ctx, func(ctx context.Context, c *dlvClient) error { return c.call(ctx, "ProcessPid", map[string]any{}, &of) })
	p, err := os.FindProcess(of.Pid)
	if err != nil || of.Pid == 0 {
		t.Fatalf("no process %d: %v", of.Pid, err)
	}
	p.Signal(syscall.SIGTERM)
	st := opdUntil(t, s, "the end", func(x opdState) bool { return x.Status == opdDetached })
	if !strings.Contains(st.Detail, "started again") {
		t.Fatalf("it says %q", st.Detail)
	}
	if err := s.setLevel(ctx, "step", "me"); err != nil {
		t.Fatal(err)
	}
	if err := s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Func: "ctl.(*R).deploy"}}); err != nil {
		t.Fatal(err)
	}
	opdUntil(t, s, "a stop in the new process", isStopped)
}

// Work at a halt that never comes to an end does not keep the operator: the connection is given up,
// which the watchdog in the pod waits for, and the next attach finds an operator that runs.
func TestOpdHeldLive(t *testing.T) {
	was := opdHeldMost
	defer func() { opdHeldMost = was }()
	s := opdToy(t)
	ctx := context.Background()
	opdHeldMost = 2 * time.Second
	if err := s.setLevel(ctx, "step", "me"); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	s.with(ctx, func(_ context.Context, c *dlvClient) error {
		<-c.Done() // whatever the reason, it does not go on by itself
		return errors.New("stuck")
	})
	st := opdUntil(t, s, "the connection given up", func(x opdState) bool { return x.Status == opdDetached })
	if d := time.Since(t0); d > 15*time.Second {
		t.Errorf("it took %s", d)
	}
	t.Log(st.Detail)
	if err := s.setLevel(ctx, "step", "me"); err != nil {
		t.Fatal(err)
	}
	if err := s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Func: "ctl.(*R).deploy"}}); err != nil {
		t.Fatal(err)
	}
	opdUntil(t, s, "a stop afterwards", isStopped)
}

// A panic stops it where it happens, also one that controller-runtime recovers, and says what it was.
func TestOpdPanicLive(t *testing.T) {
	t.Setenv("TOY_PANIC", "1")
	s := opdToy(t)
	ctx := context.Background()
	s.mu.Lock()
	s.stopOnPanic = true
	s.mu.Unlock()
	if err := s.setLevel(ctx, "step", "me"); err != nil {
		t.Fatal(err)
	}
	st := opdUntil(t, s, "the panic", isStopped)
	if st.Stop.Pass == nil || !strings.HasPrefix(st.Stop.Pass.Object, "default/") {
		t.Errorf("the pass that panicked: %+v", st.Stop.Pass)
	}
	// As on arm64, where nothing above the function that panicked can be read.
	bare := []dlvStackframe{}
	for _, f := range st.Stop.Frames {
		bare = append(bare, dlvStackframe{dlvLocation: dlvLocation{Function: &dlvFunction{Name: f.Name}}})
	}
	mute, far := net.Pipe()
	far.Close()
	if card := s.passCard(ctx, &dlvClient{conn: mute, wait: map[uint64]chan dlvReply{}, done: make(chan struct{})}, st.Stop, bare); card == nil || card.Object != st.Stop.Pass.Object {
		t.Errorf("with no stack to read it is %+v", card)
	}
	if st.Stop.Reason != "panic" || !strings.Contains(st.Stop.Detail, "a nil pointer or a bad address in ctl.broken") {
		t.Errorf("it says %q %q", st.Stop.Reason, st.Stop.Detail)
	}
}

// Leaving in the middle of anything leaves the operator running: a step, a stop, a continue.
func TestOpdSessionLiveLeave(t *testing.T) {
	s := opdToy(t)
	ctx := context.Background()
	running := func(when string) {
		t.Helper()
		c, err := s.dial(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for i := 0; i < 5; i++ {
			st, err := c.state(ctx)
			if err != nil || !st.Running {
				time.Sleep(300 * time.Millisecond)
				later, _ := c.state(ctx)
				bps, _ := c.listBreakpoints(ctx)
				for _, l := range s.log[max(0, len(s.log)-14):] {
					t.Log(l.At%100000, l.Kind, l.Text)
				}
				t.Fatalf("%s: it was left halted (%v), look %d; later running %v; now %d; thread %+v; %d breakpoints", when, err, i, later.Running, time.Now().UnixMilli()%100000, st.CurrentThread, len(bps))
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	for i := 0; i < 24; i++ {
		if err := s.setLevel(ctx, "step", "me"); err != nil {
			t.Fatal(err)
		}
		if err := s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Func: "ctl.(*R).deploy"}}); err != nil {
			t.Fatal(err)
		}
		opdUntil(t, s, "a stop", isStopped)
		when := []string{"stopped", "stepping out", "running", "snapshots"}[i%4]
		var wg sync.WaitGroup
		also := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
		switch i % 4 {
		case 1:
			s.step(ctx, "me", "stepOut")
			s.step(ctx, "me", "stepOut") // out of Reconcile, into the controller's sleep
		case 2:
			also(func() { s.step(ctx, "me", "continue") })
		case 3:
			also(func() { s.snapshot(ctx, "me", "") }) // after the detach it attaches for itself, and leaves again
			also(func() { s.step(ctx, "me", "next") })
			also(func() { s.setMarkers(ctx, "me", []opdMarker{{Kind: "trace", Func: "ctl.(*R).users"}}) })
		}
		s.detach("the test", "me")
		wg.Wait()
		if st := s.state(); st.Stop != nil || st.ResumeAt != 0 {
			t.Fatalf("%s: it still says it is stopped: %+v", when, st.Stop)
		}
		running(when)
	}

	// Many requests at once, over a marker that is reached all the time: no halt of ours may be
	// left over and look like a stop.
	if err := s.setLevel(ctx, "trace", "me"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				s.with(ctx, func(ctx context.Context, c *dlvClient) error { return nil })
				s.state()
				if i%20 == g {
					s.setMarkers(ctx, "me", []opdMarker{{Kind: "trace", Func: "ctl.(*R).users", Object: []string{"", "default/one"}[i%2]}})
				}
			}
		}()
	}
	wg.Wait()
	if st := s.state(); st.Status != opdRunning || st.Trace.Hits == 0 {
		t.Fatalf("after many requests: %s, %d hits, stop %+v", st.Status, st.Trace.Hits, st.Stop)
	}
	s.detach("the test", "me")
	running("traced")
}

// A session nobody looks at lets go of the debugger by itself, and a viewer gets the whole log.
func TestOpdSessionLiveAlone(t *testing.T) {
	was := opdRest
	opdRest = 300 * time.Millisecond
	s := opdToy(t)
	t.Cleanup(func() { opdRest = was })
	ctx := context.Background()
	if err := s.setLevel(ctx, "trace", "a script"); err != nil {
		t.Fatal(err)
	}
	opdUntil(t, s, "the way out", func(st opdState) bool { return st.Status == opdDetached })

	for i := 0; i < 600; i++ {
		s.logf("info", "", "line %d", i)
	}
	id, ch := s.join("ann", "ann")
	n := 0
	for len(ch) > 0 {
		if b, ok := <-ch; !ok {
			t.Fatalf("cut off after %d messages", n)
		} else if strings.Contains(string(b), `"type":"log"`) {
			n++
		}
	}
	if n < 600 || s.viewers() != 1 {
		t.Fatalf("%d lines, %d viewers", n, s.viewers())
	}

	// While she looks it stays; what she stopped is not another's to take.
	if err := s.setLevel(ctx, "step", "ann"); err != nil {
		t.Fatal(err)
	}
	if err := s.step(ctx, "ann", "pause"); err != nil {
		t.Fatal(err)
	}
	if err := s.heldFrom("bob"); err == nil || !strings.Contains(err.Error(), "ann") {
		t.Fatalf("bob may: %v", err)
	}
	if err := s.heldFrom("ann"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * opdRest)
	if st := s.state(); st.Status != opdStopped {
		t.Fatalf("with a viewer it is %s", st.Status)
	}
	s.leave(id)
	opdUntil(t, s, "the way out", func(st opdState) bool { return st.Status == opdDetached })
}

// A snapshot from Watch attaches for itself. Somebody who goes on to Trace meanwhile keeps the
// debugger, and what the budget took off is not forgotten by it.
func TestOpdSessionLiveSnapshotAside(t *testing.T) {
	s := opdToy(t)
	ctx := context.Background()
	s.mu.Lock()
	s.tripped, s.trippedOff = "too much", []string{"fn:ctl.(*R).deploy"}
	s.mu.Unlock()
	if _, err := s.snapshot(ctx, "ann", ""); err != nil {
		t.Fatal(err)
	}
	if st := s.state(); st.Status != opdWatching || st.Trace.Tripped == "" {
		t.Fatalf("after a snapshot from Watch: %s, tripped %q", st.Status, st.Trace.Tripped)
	}
	done := make(chan error)
	go func() { _, err := s.snapshot(ctx, "ann", ""); done <- err }()
	for s.state().Status != opdRunning {
		time.Sleep(time.Millisecond)
	}
	if err := s.setLevel(ctx, "trace", "bob"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if st := s.state(); st.Status != opdRunning || st.Level != "trace" || st.Trace.Tripped != "" {
		t.Fatalf("bob's trace is %s at %s, tripped %q", st.Status, st.Level, st.Trace.Tripped)
	}
}

// A stop on Reconcile itself, as the backup recipe sets it, shares the place with the marker that
// begins a pass: the pass is read all the same, and the marker is back when the stop is gone.
func TestOpdSessionLiveShared(t *testing.T) {
	s := opdToy(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const id = "fn:ctl.(*R).Reconcile"
	traced := func(after int64) (n int) {
		for _, p := range s.a.opdKeptPasses(s.src) {
			if p.Start > after && p.DurMs >= 0 {
				n++
			}
		}
		return n
	}
	must(s.setLevel(ctx, "step", "me"))
	must(s.setMarkers(ctx, "me", []opdMarker{{ID: id, Kind: "stop", Func: "ctl.(*R).Reconcile", Group: "recipe:backup"}}))
	from := time.Now().UnixMilli()
	st := opdUntil(t, s, "the stop", isStopped)
	must(s.finishPass(ctx, "me", false))
	opdUntil(t, s, "another stop", func(x opdState) bool { return isStopped(x) && x.Stop.N > st.Stop.N })
	for i := 0; i < 80 && traced(from) == 0; i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if traced(from) == 0 {
		t.Error("no pass was traced while it stops at Reconcile")
	}
	must(s.unmark(ctx, []string{id}, false))
	from = time.Now().UnixMilli()
	must(s.step(ctx, "me", "continue"))
	for i := 0; i < 200 && traced(from) == 0; i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if traced(from) == 0 {
		t.Error("no pass is traced after the stop is gone")
	}
}

// A stop that is kept while it lasts has its end and its values once it is over.
func TestOpdSessionLiveKept(t *testing.T) {
	s := opdToy(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.setLevel(ctx, "step", "me"))
	must(s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Func: "ctl.(*R).deploy"}}))
	st := opdUntil(t, s, "the stop", isStopped)
	_, err := s.values(ctx, 0)
	must(err)
	s.mu.Lock()
	s.stop.Kept = true
	c := *s.stop
	s.mu.Unlock()
	must(s.a.opdKeepStopBy(s.src, &c, true, "ana"))
	must(s.unmark(ctx, nil, true))
	must(s.step(ctx, "me", "continue"))
	id := opdStopID(st.Stop)
	var got *opdKeptThing
	for i := 0; i < 80; i++ {
		k, err := opdKeepOf(s.src)
		must(err)
		got, err = opdReadKept(k.keptFile(opdThingStop, id)) // from the disk, whole
		must(err)
		if got != nil && got.Stop.Until > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if got == nil || got.Stop.Until == 0 || len(got.Stop.Values) == 0 || got.By != "ana" {
		t.Fatalf("kept: %+v", got)
	}
}
func TestOpdPanicOf(t *testing.T) {
	own := opdFrame{Name: "github.com/x/pkg/ctl.(*R).users", Own: true}
	for _, c := range []struct {
		runtime []string
		want    string
	}{
		{[]string{"runtime.gopanic"}, "a call of panic"},
		{[]string{"runtime.gopanic", "runtime.panicmem", "runtime.sigpanic"}, "a nil pointer or a bad address"},
		{[]string{"runtime.gopanic", "runtime.goPanicIndex"}, "an index out of range"},
		{[]string{"runtime.gopanic", "runtime.mapassign_faststr"}, "a write to a nil map"},
		{[]string{"runtime.gopanic", "runtime.panicdottypeE"}, "a value of another type than expected"},
	} {
		var fs []opdFrame
		for _, n := range c.runtime {
			fs = append(fs, opdFrame{Name: n})
		}
		if got := opdPanicOf(append(fs, own)); got != c.want+" in ctl.(*R).users" {
			t.Errorf("%v: %q", c.runtime, got)
		}
	}
	if got := opdPanicOf([]opdFrame{{Name: "runtime.gopanic"}, {Name: "k8s.io/api/x.Do"}, own}); got != "a call of panic in x.Do" && got != "a call of panic in ctl.(*R).users" {
		t.Error(got)
	}
}

// A debugger that hangs answers nothing. While the operator runs that looks like nothing happens, and
// at a stop like a slow answer: both are noticed, and the connection is given up.
func TestOpdHangLive(t *testing.T) {
	was := opdHealthEvery
	defer func() { opdHealthEvery = was }()
	opdHealthEvery = 300 * time.Millisecond
	s := opdToy(t)
	ctx := context.Background()
	gone := func(x opdState) bool { return x.Status == opdDetached }
	if err := s.setLevel(ctx, "step", "me"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second) // asked several times, it answers
	if st := s.state(); st.Status != opdRunning {
		t.Fatalf("a debugger that answers was given up: %s %s", st.Status, st.Detail)
	}
	opdToyDlv.Signal(syscall.SIGSTOP)
	st := opdUntil(t, s, "the hanging debugger", gone)
	opdToyDlv.Signal(syscall.SIGCONT)
	if st.Detail != opdNoAnswer {
		t.Errorf("it says %q", st.Detail)
	}

	if err := s.setLevel(ctx, "step", "me"); err != nil {
		t.Fatal(err)
	}
	if err := s.setMarkers(ctx, "me", []opdMarker{{Kind: "stop", Func: "ctl.(*R).deploy"}}); err != nil {
		t.Fatal(err)
	}
	opdUntil(t, s, "a stop", isStopped)
	opdToyDlv.Signal(syscall.SIGSTOP)
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	err := s.atStop(short, func(_ context.Context, c *dlvClient) error {
		_, err := c.eval(short, dlvScope{GoroutineID: -1}, "cr", opdLoadFrame)
		return err
	})
	if err == nil {
		t.Error("a hanging debugger answered")
	}
	opdUntil(t, s, "the hanging debugger at a stop", gone)
	opdToyDlv.Signal(syscall.SIGCONT)
}

// What the budget switched off comes back by itself, and the next pass is whole again.
func TestOpdMarkersBackLive(t *testing.T) {
	was := opdBudgetBack
	defer func() { opdBudgetBack = was }()
	opdBudgetBack = time.Second
	s := opdToy(t)
	ctx := context.Background()
	if err := s.setLevel(ctx, "trace", "me"); err != nil {
		t.Fatal(err)
	}
	s.budget.SetMax(1e-6) // anything is too much
	st := opdUntil(t, s, "the limit", func(x opdState) bool { return x.Trace.Tripped != "" })
	if !strings.Contains(st.Trace.Tripped, "They come back by themselves in ") {
		t.Error(st.Trace.Tripped)
	}
	n := st.Trace.Markers
	s.budget.SetMax(0.9)
	s.mu.Lock()
	at := s.backAt
	s.mu.Unlock()
	s.markersBack(at.Add(-time.Second)) // the timer of an earlier time does nothing
	if s.state().Trace.Tripped == "" {
		t.Fatal("back by the wrong timer")
	}
	s.markersBack(at)
	st = opdUntil(t, s, "all of them back", func(x opdState) bool { return x.Trace.Tripped == "" && x.Trace.Markers > 0 })
	if st.Trace.Markers < n || st.Status != opdRunning {
		t.Errorf("%d markers, %d before, %s", st.Trace.Markers, n, st.Status)
	}
	hits := st.Trace.Hits
	opdUntil(t, s, "hits again", func(x opdState) bool { return x.Trace.Hits > hits+5 })
}

func TestOpdRealFrames(t *testing.T) {
	f := func(i int, n string, l int) opdFrame { return opdFrame{I: i, Name: n, File: "a.go", Line: l} }
	in := []opdFrame{f(0, "runtime.gopanic", 1), f(1, "runtime.sigpanic", 2), f(2, "ctl.Reconcile", 355), f(3, "c.reconcileHandler", 478), f(4, "c.reconcileHandler", 478), f(5, "?", -1), f(6, "runtime.goexit", 9), f(7, "", 0)}
	var got []int
	for _, x := range opdRealFrames(in) {
		got = append(got, x.I)
	}
	if fmt.Sprint(got) != "[0 1 2 3 6]" {
		t.Error(got)
	}
	in[1].Name = "runtime.other"
	if len(opdRealFrames(in)) != len(in) {
		t.Error("a stack with no bad address is left as it is")
	}
	at := func(ns, n string) string {
		return opdRequestText(dlvVariable{Children: []dlvVariable{{Name: "Namespace", Kind: 24, Value: ns}, {Name: "Name", Kind: 24, Value: n}}})
	}
	if at("default", "odpg") != "default/odpg" || at("\x00\ufffd", "odpg") != "" || at("", "\ufffdJK") != "" {
		t.Error("the object of a pass")
	}
	if opdTraceNum(0.14*100) != "14" {
		t.Error(opdTraceNum(0.14 * 100))
	}
}
