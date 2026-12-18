package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestQRFoldStacks(t *testing.T) {
	out := `Thread 3 (Thread 0x7f (LWP 12) "ib_io_wr-1"):
#0  0x00007f in syscall () from /lib64/libc.so.6
#1  0x0000aa in os_event::wait_low(long) () at os0event.cc:10
#2  0x0000bb in io_handler_thread ()
Thread 2 (Thread 0x7e (LWP 11) "connection"):
#0  0x00007f in poll () from /lib64/libc.so.6
#1  0x0000cc in Mysqld_socket_listener::listen_for_connection_event ()
Thread 1 (Thread 0x7d (LWP 10) "mysqld"):
#0  syscall () from /lib64/libc.so.6
#1  0x0000aa in os_event::wait_low(long) () at os0event.cc:10
#2  0x0000bb in io_handler_thread ()
=====SAMPLE
Thread 1 (Thread 0x7d (LWP 10) "mysqld"):
#0  0x00007f in syscall () from /lib64/libc.so.6
#1  0x0000aa in os_event::wait_low(long) () at os0event.cc:10
#2  0x0000bb in io_handler_thread ()
=====SAMPLE
`
	stacks, samples := qrFoldStacks(out)
	if samples != 2 {
		t.Fatalf("samples = %d", samples)
	}
	if len(stacks) != 2 || stacks[0].Count != 3 || strings.Join(stacks[0].Frames, ",") != "syscall,os_event::wait_low,io_handler_thread" {
		t.Fatalf("stacks = %+v", stacks)
	}
	if stacks[1].Count != 1 || stacks[1].Frames[1] != "Mysqld_socket_listener::listen_for_connection_event" {
		t.Fatalf("second stack = %+v", stacks[1])
	}
}

func TestQRValidateFaults(t *testing.T) {
	cards := []qrCardSpec{qrTestCard("w")}
	ok := qrFault{At: 5, Node: "w", Kind: "sigstop", HoldS: 10}
	if p := qrValidateFaults([]qrFault{ok}, cards); p.blocking() {
		t.Fatalf("valid fault refused: %v", p)
	}
	bad := []qrFault{
		{At: 5, Node: "w", Kind: "kill", HoldS: 10},
		{At: -1, Node: "w", Kind: "sigstop", HoldS: 10},
		{At: 5, Node: "w", Kind: "sigstop", HoldS: 0},
		{At: 5, Node: "w", Kind: "sigstop", HoldS: 99999},
		{At: 5, Node: "nope", Kind: "sigstop", HoldS: 10},
		{At: 5, Node: "w", Kind: "delay", HoldS: 10},
	}
	for _, f := range bad {
		if !qrValidateFaults([]qrFault{f}, cards).blocking() {
			t.Errorf("accepted %+v", f)
		}
	}
}

func TestQRFaultConfirmNeverInAScenarioFile(t *testing.T) {
	b, err := yaml.Marshal(qrFault{At: 1, Node: "w", Kind: "sigstop", HoldS: 2, Confirm: "ps-01"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "ps-01") {
		t.Fatalf("a scenario file carries the confirmation:\n%s", b)
	}
	var f qrFault
	if err := yaml.Unmarshal([]byte("at: 1\nnode: w\nkind: sigstop\nholdS: 2\nconfirm: ps-01\n"), &f); err != nil {
		t.Fatal(err)
	}
	if f.Confirm != "" {
		t.Fatal("a confirmation was read from a scenario file")
	}
}

func TestQRFaultScriptsAndWatchdog(t *testing.T) {
	f := qrFault{At: 1, Node: "w", Kind: "sigstop", HoldS: 10}
	apply := qrFaultApplyScript(f, "mysql")
	for _, want := range []string{"kill -STOP $PIDS", "sleep 70", "kill -CONT $PIDS", "nohup setsid sh $S/watchdog-sigstop.sh", "DBCANVAS_QR_WD"} {
		if !strings.Contains(apply, want) {
			t.Errorf("apply script lacks %q:\n%s", want, apply)
		}
	}
	// The watchdog is started before the fault is applied, so a failure between the two
	// can never leave the fault without its undo.
	if strings.Index(apply, "nohup setsid") > strings.Index(apply, "kill -STOP") {
		t.Error("watchdog started after the fault")
	}
	undo := qrFaultUndoScript(f, "postgres")
	if !strings.Contains(undo, "kill -CONT $PIDS") || !strings.Contains(undo, `pkill -f "$S/watchdog-sigstop.sh"`) || !strings.Contains(undo, "ENGINE=postgres") {
		t.Errorf("undo script:\n%s", undo)
	}
	fr := qrFaultApplyScript(qrFault{Kind: "fsfreeze", HoldS: 1}, "mysql")
	if !strings.Contains(fr, "case \"$M\" in /|/var|") || !strings.Contains(fr, `fsfreeze -f "$M"`) {
		t.Errorf("fsfreeze must refuse the root filesystem:\n%s", fr)
	}
	d := qrFaultApplyScript(qrFault{Kind: "delay", HoldS: 1, ReadMs: 5, WriteMs: 50}, "mysql")
	if !strings.Contains(d, `delay $LOOP 0 5 $LOOP 0 50`) || !strings.Contains(d, "dmsetup resume "+qrDMName) {
		t.Errorf("delay script:\n%s", d)
	}
	if !strings.Contains(qrUndoCmd(qrFault{Kind: "delay"}), `delay $LOOP 0 0 $LOOP 0 0`) {
		t.Error("delay undo does not reset to 0 ms")
	}
}

func TestQRStacksScriptNeverFasterThanASecond(t *testing.T) {
	s := qrStacksScript("mysql", 3, 1500*time.Millisecond, nil, true)
	if !strings.Contains(s, "sleep 1.500") || !strings.Contains(s, "seq 3") || !strings.Contains(s, "INSTALL=1") {
		t.Fatalf("script:\n%s", s)
	}
	pg := qrStacksScript("postgres", 1, time.Second, []int64{101, 202}, false)
	if !strings.Contains(pg, `T="101 202"`) {
		t.Fatalf("postgres targets:\n%s", pg)
	}
}

func TestQRFrozenServerPreset(t *testing.T) {
	b, err := os.ReadFile("queryrun_scenarios/frozen-server.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var sc qrScenario
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&sc); err != nil {
		t.Fatal(err)
	}
	if sc.Name != "Frozen server" || len(sc.Faults) != 1 || sc.Faults[0].Confirm != "" {
		t.Fatalf("scenario = %+v", sc)
	}
	for i := range sc.Cards {
		sc.Cards[i].StackID, sc.Cards[i].NodeID = 1, "n" // the server is chosen when it loads
	}
	if p := qrValidate(sc.Cards); p.blocking() {
		t.Fatalf("cards: %v", p)
	}
	if p := qrValidateFaults(sc.Faults, sc.Cards); p.blocking() {
		t.Fatalf("faults: %v", p)
	}
	if p := qrValidateExpect(sc.Expect, sc.Cards); p.blocking() {
		t.Fatalf("expect: %v", p)
	}
}

// TestQRDumpFaultScripts writes the node scripts to $QR_DUMP, to try them on a node by hand.
func TestQRDumpFaultScripts(t *testing.T) {
	dir := os.Getenv("QR_DUMP")
	if dir == "" {
		t.Skip("QR_DUMP not set")
	}
	w := func(name, s string) {
		if err := os.WriteFile(dir+"/"+name, []byte(s+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("qr-needs.sh", "ENGINE=mysql\n"+qrNeedsScript)
	w("qr-prep.sh", qrSlowDiskScript("mysql", 4))
	w("qr-undo.sh", qrUndoSlowDiskScript())
	for _, k := range []string{"sigstop", "fsfreeze", "dmsuspend"} {
		f := qrFault{Kind: k, HoldS: 3}
		w("qr-"+k+"-on.sh", qrFaultApplyScript(f, "mysql"))
		w("qr-"+k+"-off.sh", qrFaultUndoScript(f, "mysql"))
	}
	d := qrFault{Kind: "delay", HoldS: 3, ReadMs: 20, WriteMs: 100}
	w("qr-delay-on.sh", qrFaultApplyScript(d, "mysql"))
	w("qr-delay-off.sh", qrFaultUndoScript(d, "mysql"))
	w("qr-stacks.sh", qrStacksScript("mysql", 2, time.Second, nil, true))
	w("qr-gcore.sh", qrGcoreScript("mysql", true))
	w("qr-wd-test.sh", "ENGINE=mysql\n"+qrServerPreamble+qrWatchdog(qrFault{Kind: "sigstop"}, 5))
}
