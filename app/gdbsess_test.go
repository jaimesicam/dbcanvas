package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// These are the exact console lines gdb emits while loading the real core this feature was built
// against — captured from the node, not invented. Getting the attribution wrong here is not a
// cosmetic bug: the page told the user there were no symbols for the executable while showing
// file, line and arguments that could only have come from them.
func TestGDBReadingAttribution(t *testing.T) {
	lines := []struct {
		in   string
		want string // "" when the line is not a "Reading symbols from"
	}{
		{"Reading symbols from /sysroot/mysqld...", "/sysroot/mysqld"},
		{"Reading symbols from /usr/lib/debug//sysroot/mysqld-8.0.16-7.1.el8.x86_64.debug...",
			"/usr/lib/debug//sysroot/mysqld-8.0.16-7.1.el8.x86_64.debug"},
		// Every one of these has a dot in it, which is what the first version choked on.
		{"Reading symbols from /usr/lib64/libpthread-2.28.so...", "/usr/lib64/libpthread-2.28.so"},
		{"Reading symbols from /usr/lib64/libaio.so.1.0.1...", "/usr/lib64/libaio.so.1.0.1"},
		{"Reading symbols from .gnu_debugdata for /usr/lib64/libnuma.so.1.0.0...",
			".gnu_debugdata for /usr/lib64/libnuma.so.1.0.0"},
		{"(no debugging symbols found)...done.", ""},
		{"Program terminated with signal SIGSEGV, Segmentation fault.", ""},
	}
	for _, c := range lines {
		m := gdbReadingRe.FindStringSubmatch(c.in)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != c.want {
			t.Errorf("%q -> %q, want %q", c.in, got, c.want)
		}
	}
}

// The signal is only ever said once, on the console stream, while the core is loading. `info
// program` cannot be asked afterwards: on a core file it answers "The program being debugged is
// not being run", which is what the first version of this shipped as the crash summary.
func TestGDBTerminatedLine(t *testing.T) {
	m := gdbTerminatedRe.FindStringSubmatch("Program terminated with signal SIGSEGV, Segmentation fault.")
	if m == nil {
		t.Fatal("the terminated line did not match")
	}
	if m[1] != "SIGSEGV" || m[2] != "Segmentation fault." {
		t.Errorf("signal = %q, meaning = %q", m[1], m[2])
	}
	if gdbTerminatedRe.MatchString("The program being debugged is not being run.") {
		t.Error("`info program`'s reply must not be read as a signal")
	}
}

// A whole session's console stream, replayed: only the executable's own verdict may set the
// symbol warning.
func TestGDBSymbolVerdictIsAttributed(t *testing.T) {
	sess := &gdbSession{tgt: gdbTarget{Binary: "/sysroot/mysqld"}, subs: map[int]chan []byte{}}
	for _, ln := range []string{
		"Reading symbols from /sysroot/mysqld...",
		"Reading symbols from /usr/lib/debug//sysroot/mysqld-8.0.16-7.1.el8.x86_64.debug...",
		"Program terminated with signal SIGSEGV, Segmentation fault.",
		"Reading symbols from /usr/lib64/libpthread-2.28.so...",
		"(no debugging symbols found)...done.",
		"Reading symbols from /usr/lib64/libaio.so.1.0.1...",
		"(no debugging symbols found)...done.",
	} {
		sess.onStream(miConsoleOut, ln)
	}
	if sess.symbols != "" {
		t.Errorf("symbols verdict = %q — those warnings were about the libraries", sess.symbols)
	}
	if sess.signal != "SIGSEGV" || sess.sigText != "Segmentation fault" {
		t.Errorf("signal = %q / %q", sess.signal, sess.sigText)
	}

	// And when it really is the executable, it has to be said.
	sess2 := &gdbSession{tgt: gdbTarget{Binary: "/usr/sbin/mysqld"}, subs: map[int]chan []byte{}}
	sess2.onStream(miConsoleOut, "Reading symbols from /usr/sbin/mysqld...")
	sess2.onStream(miConsoleOut, "(no debugging symbols found)...done.")
	if sess2.symbols == "" {
		t.Error("the executable having no symbols was not reported")
	}
}

// `thread apply all bt` is the command people run first, and this is what it becomes: every
// thread's stack in one reply, each carrying the stack's REAL depth rather than the number of
// frames printed. The depth is the part the command cannot give you — it prints what it prints,
// and a window of forty frames out of 1,085 looks exactly like a stack of forty.
func TestGDBThreadStacksCarryTheRealDepth(t *testing.T) {
	cli, fake, _ := newMIFake(t,
		`^done,stack=[frame={level="0",addr="0x1",func="_int_malloc",from="/lib64/libc.so.6"},`+
			`frame={level="1",addr="0x2",func="fts_query_visitor(fts_ast_oper_t, fts_ast_node_t*, void*)"}]`,
		`^done,depth="1085"`,
		`^done,stack=[frame={level="0",addr="0x3",func="poll",from="/lib64/libc.so.6"}]`,
		`^done,depth="4"`)
	sess := &gdbSession{
		subs:         map[int]chan []byte{},
		cli:          cli,
		thread:       "2", // selecting another thread to read it must not move the signal marker
		signalThread: "1",
		threads:      []miThread{{ID: "1", Target: "Thread 0x76 (LWP 9756)"}, {ID: "2", Name: "ib_io_rd"}},
	}
	stacks, err := sess.threadStacks(context.Background())
	if err != nil {
		t.Fatalf("threadStacks: %v", err)
	}
	if len(stacks) != 2 {
		t.Fatalf("stacks = %d, want one per thread", len(stacks))
	}
	if !stacks[0].Signal {
		t.Error("the thread that took the signal is not marked")
	}
	if stacks[1].Signal {
		t.Error("thread 2 is only selected, not signalled — it must not be marked as taking the signal")
	}
	if stacks[0].Depth != 1085 {
		t.Errorf("depth = %d, want the whole stack's 1085 rather than the frames returned", stacks[0].Depth)
	}
	if len(stacks[0].Frames) != 2 || stacks[0].Frames[0].Func != "_int_malloc" {
		t.Errorf("frames = %+v", stacks[0].Frames)
	}
	if stacks[1].Name != "ib_io_rd" {
		t.Errorf("thread 2 name = %q — a thread that named itself says more than its LWP", stacks[1].Name)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.written) != 4 {
		t.Fatalf("sent %d commands, want two per thread: %v", len(fake.written), fake.written)
	}
}

// One thread gdb cannot unwind is not a failed request: the other fifty-nine are still the answer,
// and the row says what happened to this one.
func TestGDBThreadStacksSurviveOneBadThread(t *testing.T) {
	cli, _, _ := newMIFake(t, `^error,msg="Invalid thread id: 2"`)
	sess := &gdbSession{subs: map[int]chan []byte{}, cli: cli, threads: []miThread{{ID: "2"}}}
	stacks, err := sess.threadStacks(context.Background())
	if err != nil {
		t.Fatalf("threadStacks: %v", err)
	}
	if len(stacks) != 1 || stacks[0].Error == "" {
		t.Fatalf("stacks = %+v, want one row carrying gdb's message", stacks)
	}
}

// `bt full` is per frame in MI, and the reply has to come back keyed by the frame LEVEL rather
// than by position: the pane it fills has collapsed recursion in it, so its rows are not levels.
func TestGDBFrameVarsAreKeyedByLevel(t *testing.T) {
	cli, _, _ := newMIFake(t,
		`^done,variables=[{name="node",arg="1",type="fts_ast_node_t *",value="0x7602d0001234"}]`,
		`^error,msg="No symbol table info available."`,
		`^done,variables=[{name="state",type="fts_query_t *",value="0x7602d0005678"}]`)
	sess := &gdbSession{subs: map[int]chan []byte{}, cli: cli}
	got, err := sess.frameVars(context.Background(), "1", []int{4, 5, 6})
	if err != nil {
		t.Fatalf("frameVars: %v", err)
	}
	if len(got[4]) != 1 || got[4][0].Name != "node" || !got[4][0].Arg {
		t.Errorf("frame 4 = %+v", got[4])
	}
	// A frame with no debug information has no locals, which is an answer rather than a failure —
	// it must not take the other frames down with it.
	if _, ok := got[5]; ok {
		t.Errorf("frame 5 = %+v, want nothing", got[5])
	}
	if len(got[6]) != 1 || got[6][0].Name != "state" {
		t.Errorf("frame 6 = %+v", got[6])
	}
}

// A gdb that went away on its own is a session that ended, not a core that could not be read; and
// closing a session that ended or failed clears what it said, though there is no gdb to stop.
func TestGDBSessionEndedAndCleared(t *testing.T) {
	cli, _, _ := newMIFake(t)
	sess := &gdbSession{subs: map[int]chan []byte{}, cli: cli, core: "core.1", status: "ready", threads: []miThread{{ID: "1"}}}
	cli.Close()
	sess.watch(cli)
	if st := sess.snapshot(); st.Status != "ended" || st.Core != "core.1" || st.Detail == "" || len(st.Threads) != 0 {
		t.Fatalf("after gdb went away: %+v", st)
	}
	for _, status := range []string{"ended", "error"} {
		sess.setStatus(status, "why")
		sess.teardown("closed from the page")
		if st := sess.snapshot(); st.Status != "idle" || st.Detail != "" || st.Core != "" {
			t.Errorf("closing a session in %q left %+v", status, st)
		}
	}
	sess.setStatus("loading", "reading core.1")
	sess.teardown("closed from the page")
	if st := sess.snapshot(); st.Status != "loading" {
		t.Errorf("a core being read was cleared: %+v", st)
	}
}

// The page can connect while the client's server binary is not known yet: opening a core reads the
// client again instead of refusing with what was true then.
func TestGDBTargetNow(t *testing.T) {
	a := newTestApp(t)
	if _, ok := a.gdbTargetNow(gdbTarget{StackID: 999, NodeID: "n1"}); ok {
		t.Error("a target was found for a stack that does not exist")
	}
}

func TestGDBTargetNowHiddenClient(t *testing.T) {
	app, _, st := newHelperTest(t)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	old := gdbTarget{StackID: st.ID, NodeID: nid}
	if _, ok := app.gdbTargetNow(old); ok {
		t.Error("a target was found for a client that was never built")
	}
	coreHelpers.update(st.ID, nid, true, func(h *coreHelper) {
		h.State, h.ContainerID, h.Key, h.Binary = "ready", "cid-1", coreHelperKeyOf(c), "/usr/sbin/mysqld"
	})
	if tgt, ok := app.gdbTargetNow(old); !ok || tgt.Binary != "/usr/sbin/mysqld" || tgt.ContainerID == "" || tgt.key() != old.key() {
		t.Errorf("the built client: %v %+v", ok, tgt)
	}
}

func TestGDBOOMKillsIn(t *testing.T) {
	for in, want := range map[string]int64{
		"low 0\nhigh 0\nmax 9120\noom 7\noom_kill 6\noom_group_kill 0\n": 6,
		"oom 0\noom_kill 0\n": 0,
		"":                    -1,
	} {
		if got := gdbOOMKillsIn(in); got != want {
			t.Errorf("%q = %d, want %d", in, got, want)
		}
	}
}

// One listing at a time on a node, and those who ask while it runs share the next one.
func TestGDBListGate(t *testing.T) {
	g := &gdbListGate{}
	var runs, now, most atomic.Int32
	started, release := make(chan struct{}, 8), make(chan struct{})
	list := func(ctx context.Context) (ExecResult, error) {
		if n := now.Add(1); n > most.Load() {
			most.Store(n)
		}
		started <- struct{}{}
		<-release
		now.Add(-1)
		return ExecResult{Code: int(runs.Add(1))}, ctx.Err()
	}
	codes := make(chan int, 8)
	ask := func(ctx context.Context) {
		r, err := g.do(ctx, list)
		if err != nil {
			r.Code = -1
		}
		codes <- r.Code
	}
	ctx, cancel := context.WithCancel(context.Background())
	go ask(ctx)
	<-started
	cancel() // the first asker leaves; its listing goes on
	if c := <-codes; c != -1 {
		t.Errorf("the one who left got %d", c)
	}
	for i := 0; i < 5; i++ {
		go ask(context.Background())
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		g.mu.Lock()
		waiting := g.next != nil
		g.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("nobody waits for the next listing")
		}
	}
	time.Sleep(50 * time.Millisecond) // the other askers join
	close(release)
	for i := 0; i < 5; i++ {
		if c := <-codes; c < 2 {
			t.Errorf("asker %d got listing %d, which began before it asked", i, c)
		}
	}
	if runs.Load() >= 6 || most.Load() != 1 {
		t.Errorf("%d listings for 6 askers, %d at once; want shared, one at a time", runs.Load(), most.Load())
	}
}
