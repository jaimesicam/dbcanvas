package main

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// A fake node for the arm, poll and disarm scripts: ROOT for /etc and /var, PROCFS for /proc, and
// fake pgrep, prlimit (it rewrites the fake limits file), systemctl and my_print_defaults.
type fakeArmNode struct {
	root, proc, bin, log string
}

func newFakeArmNode(t *testing.T, pattern string) fakeArmNode {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	d := t.TempDir()
	n := fakeArmNode{root: filepath.Join(d, "root"), proc: filepath.Join(d, "proc"), bin: filepath.Join(d, "bin"), log: filepath.Join(d, "calls.log")}
	for _, p := range []string{n.bin, filepath.Join(n.proc, "4242"), filepath.Join(n.proc, "sys/kernel"), filepath.Join(n.root, "etc/my.cnf.d"), filepath.Join(n.root, "etc/systemd/system"), filepath.Join(n.root, "var/lib/mysql")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w := func(p, s string, mode os.FileMode) {
		if err := os.WriteFile(p, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	w(filepath.Join(n.proc, "4242/limits"), "Limit                     Soft Limit           Hard Limit           Units\nMax core file size        0                    unlimited            bytes\n", 0o644)
	w(filepath.Join(n.proc, "4242/cgroup"), "0::/system.slice/mysqld.service\n", 0o644)
	w(filepath.Join(n.proc, "4242/cmdline"), "/usr/sbin/mysqld\x00--basedir=/usr\x00", 0o644)
	w(filepath.Join(n.proc, "sys/kernel/core_pattern"), pattern+"\n", 0o644)
	w(filepath.Join(n.root, "etc/my.cnf"), "[mysqld]\ndatadir=/var/lib/mysql\n!includedir /etc/my.cnf.d\n", 0o644)
	w(filepath.Join(n.bin, "pgrep"), "#!/bin/sh\necho \"pgrep $*\" >> \"$LOG\"\n[ \"$1\" = -o ] && { echo 4242; exit 0; }\nexit 1\n", 0o755)
	w(filepath.Join(n.bin, "prlimit"), `#!/bin/bash
echo "prlimit $*" >> "$LOG"
pid=${2}; v=${3#--core=}; s=${v%%:*}; h=${v#*:}
printf 'Limit  Soft Limit  Hard Limit  Units\nMax core file size        %s                    %s            bytes\n' "$s" "$h" > "$PROCFS/$pid/limits"
`, 0o755)
	w(filepath.Join(n.bin, "systemctl"), "#!/bin/sh\necho \"systemctl $*\" >> \"$LOG\"\n[ \"$1\" = show ] && echo 0\nexit 0\n", 0o755)
	w(filepath.Join(n.bin, "my_print_defaults"), "#!/bin/sh\necho --datadir=/var/lib/mysql\n", 0o755)
	return n
}

func (n fakeArmNode) run(t *testing.T, script string) string {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+n.bin+":"+os.Getenv("PATH"), "ROOT="+n.root, "PROCFS="+n.proc, "LOG="+n.log)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

func (n fakeArmNode) read(t *testing.T, p string) string {
	t.Helper()
	b, _ := os.ReadFile(p)
	return string(b)
}

// Arming a VM: the limit is raised, the unit and mysqld get drop-ins (from their next start), a
// core_pattern that throws cores away is pointed at the crash directory; disarming puts it all back.
func TestCoreArmAndDisarmScripts(t *testing.T) {
	n := newFakeArmNode(t, "|/bin/false")
	out := n.run(t, "ENGINE=mysql\nVM=1\n"+coreArmScript)
	kv, multi := coreArmParse(out)
	if kv["armed"] != "1" || kv["limit_before"] != "0:unlimited" || kv["limit"] != "unlimited:unlimited" || kv["unit"] != "mysqld.service" || kv["corefile"] != "0" {
		t.Fatalf("arm answered:\n%s", out)
	}
	if kv["pattern_now"] != coreArmCrashDir+"/core.%e.%p.%t" {
		t.Errorf("core_pattern now %q", kv["pattern_now"])
	}
	if len(multi["change"]) != 2 || len(multi["pending"]) != 2 {
		t.Errorf("changes %q, pending %q", multi["change"], multi["pending"])
	}
	if !strings.Contains(n.read(t, filepath.Join(n.root, "etc/systemd/system/mysqld.service.d/dbcanvas-core.conf")), "LimitCORE=infinity") {
		t.Error("no LimitCORE drop-in")
	}
	if !strings.Contains(n.read(t, filepath.Join(n.root, "etc/my.cnf.d/zz-dbcanvas-core.cnf")), "core-file") {
		t.Error("no core-file option file")
	}
	if fi, err := os.Stat(filepath.Join(n.root, coreArmCrashDir)); err != nil || fi.Mode()&os.ModeSticky == 0 {
		t.Errorf("crash directory: %v %v", fi, err)
	}
	if ready, why := coreArmReady("mysql", true, kv); ready || len(why) != 1 || !strings.Contains(why[0], "core-file") {
		t.Errorf("ready %v, why %q: mysqld has no core-file until it restarts", ready, why)
	}
	// Arming again keeps what was there first.
	n.run(t, "ENGINE=mysql\nVM=1\n"+coreArmScript)
	state := n.read(t, filepath.Join(n.root, coreArmStateDir, "state"))
	if strings.Count(state, "limit=") != 1 || !strings.Contains(state, "limit=0:unlimited") || !strings.Contains(state, "core_pattern=|/bin/false") {
		t.Errorf("state after a second arm:\n%s", state)
	}

	out = n.run(t, coreDisarmScript)
	kv, multi = coreArmParse(out)
	if kv["disarmed"] != "1" || len(multi["restored"]) != 4 {
		t.Fatalf("disarm answered:\n%s", out)
	}
	if got := strings.TrimSpace(n.read(t, filepath.Join(n.proc, "sys/kernel/core_pattern"))); got != "|/bin/false" {
		t.Errorf("core_pattern after disarm: %q", got)
	}
	if !strings.Contains(n.read(t, filepath.Join(n.proc, "4242/limits")), "Max core file size        0 ") {
		t.Errorf("limit after disarm: %s", n.read(t, filepath.Join(n.proc, "4242/limits")))
	}
	for _, p := range []string{"etc/systemd/system/mysqld.service.d/dbcanvas-core.conf", "etc/my.cnf.d/zz-dbcanvas-core.cnf", coreArmStateDir + "/state"} {
		if _, err := os.Stat(filepath.Join(n.root, p)); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
	if !strings.Contains(n.read(t, n.log), "systemctl daemon-reload") {
		t.Error("no daemon-reload")
	}
}

// systemd-coredump on a VM gets its size limits raised; the pattern is left alone.
func TestCoreArmSystemdCoredump(t *testing.T) {
	n := newFakeArmNode(t, "|/usr/lib/systemd/systemd-coredump %P %u %g %s %t %c %h")
	out := n.run(t, "ENGINE=postgres\nVM=1\n"+coreArmScript)
	kv, _ := coreArmParse(out)
	if kv["armed"] != "1" || !strings.HasPrefix(kv["pattern_now"], "|/usr/lib/systemd/systemd-coredump") {
		t.Fatalf("arm answered:\n%s", out)
	}
	conf := n.read(t, filepath.Join(n.root, "etc/systemd/coredump.conf.d/dbcanvas-core.conf"))
	if !strings.Contains(conf, "ProcessSizeMax=32G") || !strings.Contains(conf, "ExternalSizeMax=32G") {
		t.Errorf("coredump drop-in: %q", conf)
	}
	if ready, why := coreArmReady("postgres", true, kv); !ready {
		t.Errorf("not ready: %q", why)
	}
}

// A container whose core would land on the host is refused, and nothing is changed (D11).
func TestCoreArmContainerRefused(t *testing.T) {
	n := newFakeArmNode(t, "|/usr/lib/systemd/systemd-coredump %P")
	kv, _ := coreArmParse(n.run(t, "ENGINE=mysql\nVM=0\n"+coreArmScript))
	if !strings.Contains(kv["refuse"], "Docker host") || kv["armed"] != "" {
		t.Errorf("refusal: %q", kv)
	}
	if _, err := os.Stat(filepath.Join(n.root, coreArmStateDir)); err == nil {
		t.Error("a refused arm left its state directory")
	}
	if b := n.read(t, n.log); strings.Contains(b, "prlimit") {
		t.Errorf("a refused arm changed the limit: %s", b)
	}
	// A plain file name lands in the container's working directory: armed.
	n2 := newFakeArmNode(t, "core")
	if kv, _ := coreArmParse(n2.run(t, "ENGINE=mysql\nVM=0\n"+coreArmScript)); kv["armed"] != "1" {
		t.Errorf("a container with core_pattern=core: %q", kv)
	}
}

// The poll lists a new core of the server, not one DBCanvas took, not another program's, and
// raises the limit of a server that restarted without it.
func TestCoreArmPollScript(t *testing.T) {
	// The poll runs on Linux nodes and uses GNU find (-printf, -newermt @N); macOS's find has neither.
	if exec.Command("find", ".", "-maxdepth", "0", "-newermt", "@0", "-printf", "").Run() != nil {
		t.Skip("find is not GNU find")
	}
	n := newFakeArmNode(t, "|/usr/lib/systemd/systemd-coredump %P")
	mk := func(rel string) string {
		p := filepath.Join(n.root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, 200<<10), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	crash := mk("var/lib/systemd/coredump/core.mysqld.27.0123456789abcdef0123456789abcdef.4100.1797927541000000.zst")
	mk("var/lib/systemd/coredump/core.sshd.0.0123456789abcdef0123456789abcdef.77.1797927541000000.zst")
	live := mk("var/crash/core.mysqld.4242.1797927000")
	if err := os.MkdirAll(live+".beside", 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(live+".beside/writer.json", []byte("{}"), 0o644)
	inData := mk("var/lib/mysql/core.4100")
	// %e is the thread that crashed: the core's own notes say whose it is.
	thread := mk("var/lib/dbcanvas-crash/core.ib_srv_err.28219.1798104905")
	elfCore(t, thread, "/usr/sbin/mysqld --core-file", "/usr/sbin/mysqld", "/usr/sbin/mysqld", "/usr/lib/libc.so.6")
	other := mk("var/lib/dbcanvas-crash/core.vi.99.1798104905")
	elfCore(t, other, "vi /usr/sbin/mysqld", "/usr/bin/vi", "/usr/bin/vi", "/usr/lib/libc.so.6")
	out := n.run(t, "ENGINE=mysql\nSINCE=0\n"+coreArmPollScript)
	kv, _ := coreArmParse(out)
	if kv["pid"] != "4242" || kv["reraised"] != "1" || kv["limit"] != "unlimited:unlimited" {
		t.Errorf("poll answered:\n%s", out)
	}
	var got []string
	for _, ln := range strings.Split(out, "\n") {
		if f := strings.Split(ln, "\t"); len(f) == 4 && f[0] == "core" {
			got = append(got, f[3])
		}
	}
	want := []string{inData, crash, thread}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("cores: %q", got)
	}
}

// elfCore writes the start of a core as the kernel does: the notes first, with the command line
// (NT_PRPSINFO) and the mapped files (NT_FILE), then 200 KiB of memory.
func elfCore(t *testing.T, p, args string, files ...string) {
	t.Helper()
	le := binary.LittleEndian
	note := func(kind uint32, desc []byte) []byte {
		b := le.AppendUint32(le.AppendUint32(le.AppendUint32(nil, 5), uint32(len(desc))), kind)
		b = append(b, "CORE\x00\x00\x00\x00"...)
		b = append(b, desc...)
		return append(b, make([]byte, (4-len(b)%4)%4)...)
	}
	ps := make([]byte, 136)
	copy(ps[56:], args)
	fd := le.AppendUint64(le.AppendUint64(nil, uint64(len(files))), 4096)
	for i := range files {
		for _, v := range []uint64{0x400000 + uint64(i)<<12, 0x401000 + uint64(i)<<12, uint64(i)} {
			fd = le.AppendUint64(fd, v)
		}
	}
	fd = append(fd, strings.Join(files, "\x00")+"\x00"...)
	notes := append(note(3, ps), note(0x46494c45, fd)...)
	h := make([]byte, 64+56)
	copy(h, "\x7fELF\x02\x01\x01")
	le.PutUint16(h[16:], 4)
	le.PutUint64(h[32:], 64)
	le.PutUint32(h[64:], 4)
	le.PutUint64(h[64+8:], 120)
	le.PutUint64(h[64+32:], uint64(len(notes)))
	if err := os.WriteFile(p, append(append(h, notes...), make([]byte, 200<<10)...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The watcher with a fake exec: arm, a crash core appears, it is caught once (beside files,
// collection, the record that makes it how:"crash", the bell); disarm forgets the node.
func TestCoreArmWatchFlow(t *testing.T) {
	withQRLinkDir(t)
	coreArms.Lock()
	coreArms.loaded, coreArms.m = false, map[string]*coreArm{}
	coreArms.Unlock()
	var mu sync.Mutex
	var scripts []string
	pollOut := "pid=4242\nlimit=unlimited:unlimited\nnow=1797930000\n"
	oldExec, oldCollect, oldNotify := coreArmExec, coreArmCollect, coreArmNotify
	t.Cleanup(func() {
		coreArmExec, coreArmCollect, coreArmNotify = oldExec, oldCollect, oldNotify
		coreArms.Lock()
		coreArms.loaded, coreArms.m = false, map[string]*coreArm{}
		coreArms.Unlock()
	})
	coreArmExec = func(a *App, ctx context.Context, stackID int64, nodeID, script string, tools bool, timeout time.Duration) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		scripts = append(scripts, script)
		switch {
		case strings.Contains(script, "echo \"armed=1\""):
			return "pid=4242\npattern=core\nlimit_before=0:unlimited\nlimit=unlimited:unlimited\nunit=\ncorefile=1\nchange=the core size limit is raised\npattern_now=core\narmed=1\n", nil
		case strings.Contains(script, "SINCE="):
			return pollOut, nil
		case strings.Contains(script, "caught-by.txt"):
			if !tools {
				t.Error("the catch needs the collector sent")
			}
			return "beside=/var/crash/core-crash-mysql-1.beside\n", nil
		case strings.Contains(script, "disarmed=1"):
			return "restored=the core size limit of pid 4242 is back to 0\ndisarmed=1\n", nil
		}
		return "", nil
	}
	var collected []string
	coreArmCollect = func(a *App, t qrFaultTarget, core string) (bool, string) {
		collected = append(collected, core)
		return true, "/coredumps/dbcanvas/lab-ps-01/cores"
	}
	var bells []string
	coreArmNotify = func(a *App, stackID int64, severity, title, body, nodeID string) {
		bells = append(bells, severity+": "+title+": "+body)
	}

	app := &App{}
	x := &coreArm{StackID: 3, NodeID: "ps-01", Label: "ps-01", Engine: "mysql"}
	if err := app.coreArmNode(context.Background(), x); err != nil {
		t.Fatal(err)
	}
	if v := coreArmView(3, "ps-01"); v == nil || !v.Ready || v.Limit != "unlimited:unlimited" {
		t.Fatalf("armed view: %+v", v)
	}
	if nodes := coreArmOffer(false); !nodes.OK || nodes.Why == "" {
		t.Errorf("a container's offer says it is checked: %+v", nodes)
	}

	app.coreArmPollAll(context.Background())
	if len(collected) != 0 || len(bells) != 0 {
		t.Fatal("caught a core that is not there")
	}
	core := "/var/lib/systemd/coredump/core.mysqld.27.0123456789abcdef0123456789abcdef.4100.1797927541000000.zst"
	young := "/var/lib/mysql/core.4300"
	pollOut += "core\t900000000\t1797929000\t" + core + "\ncore\t5000000\t1797929990\t" + young + "\n"
	app.coreArmPollAll(context.Background())
	app.coreArmPollAll(context.Background())
	if len(collected) != 1 || collected[0] != core {
		t.Fatalf("collected %q (a core still being written waits)", collected)
	}
	if len(bells) != 1 || !strings.HasPrefix(bells[0], "error: Crash core caught: ps-01") {
		t.Errorf("bells: %q", bells)
	}
	catch := ""
	for _, s := range scripts {
		if strings.Contains(s, "caught-by.txt") {
			catch = s
		}
	}
	if !strings.Contains(catch, "CORE='"+core+"'") || !strings.Contains(catch, "P=4100\n") {
		t.Errorf("the catch script: %.300q", catch)
	}
	l := coreQRLinkFor("/coredumps/dbcanvas/lab-ps-01/cores", coreQRCoreName(core))
	if l == nil || l.Source != coreLinkCrash || !strings.Contains(l.Text, "Caught by the armed watch: ps-01 crashed") {
		t.Fatalf("the crash record: %+v", l)
	}
	if v := coreArmView(3, "ps-01"); len(v.Caught) != 1 || !v.Caught[0].Collecting || v.Seen != nil {
		t.Errorf("caught: %+v", v)
	}
	// A take's own core (its collection claimed it) is left alone.
	coreCollectClaim(3, "ps-01", "/var/crash/core.mysqld.4242.1")
	pollOut = strings.Replace(pollOut, "now=1797930000", "now=1797930100", 1) + "core\t5000000\t1797929000\t/var/crash/core.mysqld.4242.1\n"
	app.coreArmPollAll(context.Background())
	if len(collected) != 2 || collected[1] != young {
		t.Errorf("collected %q", collected)
	}

	// The server restarts and no core comes: the bell says so after a few looks.
	pollOut = "pid=5555\nlimit=unlimited:unlimited\nnow=1797931000\n"
	n := len(bells)
	for i := 0; i < coreArmNoCorePolls+1; i++ {
		app.coreArmPollAll(context.Background())
	}
	if len(bells) != n+1 || !strings.Contains(bells[n], "Server restarted with no core") || !strings.Contains(bells[n], "pid 4242, then 5555") {
		t.Errorf("bells: %q", bells[n:])
	}

	put, err := app.coreDisarmNode(context.Background(), 3, "ps-01")
	if err != nil || len(put) != 1 || coreArmView(3, "ps-01") != nil {
		t.Errorf("disarm: %q %v", put, err)
	}
}

func TestCoreArmCrashHowInList(t *testing.T) {
	withQRLinkDir(t)
	_, _, st := newHelperTest(t)
	c := helperCore(st.ID, "core.mysqld.27.0123456789abcdef0123456789abcdef.4100.1797927541000000", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	recordCoreQRLink(coreQRLink{Source: coreLinkCrash, Kind: "crash", Server: "ps1", StackID: st.ID, NodeID: "ps1",
		CoreDir: c.CoreDir, CorePath: "/var/lib/systemd/coredump/" + c.Core + ".zst", CrashAt: "2026-12-22T10:00:00Z"})
	h := coreHelper{StackID: st.ID, NodeID: coreHelperNodeID(coreHelperKeyOf(c)), Key: coreHelperKeyOf(c), State: "ready", ContainerID: "cid"}
	tgt := coreHelperTarget(st, h)
	e := coreListEntryOf(nil, tgt, gdbCore{Name: c.Core, Signal: "SIGABRT"})
	if e.How != "crash" || e.TakenBy == nil || e.TakenBy.Source != coreLinkCrash {
		t.Errorf("how %q, takenBy %+v", e.How, e.TakenBy)
	}
}

func TestCoreArmRequestValidate(t *testing.T) {
	if (coreArmRequest{StackID: 1, NodeID: "ps-01"}).validate() != nil {
		t.Error("a good request refused")
	}
	if (coreArmRequest{StackID: 0, NodeID: "ps-01"}).validate() == nil || (coreArmRequest{StackID: 1, NodeID: "a b"}).validate() == nil {
		t.Error("a bad request accepted")
	}
	found := 0
	for _, r := range apiRoutes() {
		if r.Path == "/api/gdb/cores/arm" && (r.Method == "POST" || r.Method == "DELETE") {
			found++
		}
	}
	if found != 2 {
		t.Errorf("routes: %d", found)
	}
}

// PXC's my.cnf has no !includedir (cdt6 on a VM): arming adds a marked core-file line under
// [mysqld] in my.cnf itself, once, and disarming takes exactly that out again.
func TestCoreArmMyCnfWithoutIncludedir(t *testing.T) {
	n := newFakeArmNode(t, "|/usr/lib/systemd/systemd-coredump %P")
	orig := "[client]\nsocket=/var/lib/mysql/mysql.sock\n\n[mysqld]\ndatadir=/var/lib/mysql\nwsrep_provider=/usr/lib64/galera4/libgalera_smm.so\n"
	cnf := filepath.Join(n.root, "etc/my.cnf")
	if err := os.WriteFile(cnf, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	out := n.run(t, "ENGINE=mysql\nVM=1\n"+coreArmScript)
	_, multi := coreArmParse(out)
	if len(multi["warn"]) != 0 || !strings.Contains(strings.Join(multi["pending"], "\n"), "/etc/my.cnf") {
		t.Fatalf("arm answered:\n%s", out)
	}
	want := "[client]\nsocket=/var/lib/mysql/mysql.sock\n\n[mysqld]\n" + coreArmMyCnfMark + "\ncore-file\ndatadir=/var/lib/mysql\nwsrep_provider=/usr/lib64/galera4/libgalera_smm.so\n"
	if got := n.read(t, cnf); got != want {
		t.Fatalf("my.cnf after arm:\n%s", got)
	}
	n.run(t, "ENGINE=mysql\nVM=1\n"+coreArmScript) // armed again: the state's mycnf_line is newer than the server, so no second line
	if got := n.read(t, cnf); got != want {
		t.Fatalf("my.cnf after a second arm:\n%s", got)
	}
	out = n.run(t, coreDisarmScript)
	if !strings.Contains(out, "took the marked core-file line out") {
		t.Errorf("disarm answered:\n%s", out)
	}
	if got := n.read(t, cnf); got != orig {
		t.Errorf("my.cnf after disarm:\n%s", got)
	}
}

// Armed without core-file (cdt6 pxc-2): not ready; once mysqld restarts and reads the core-file
// line, the next poll makes it ready and drops the warning and what was pending.
func TestCoreArmReadyAfterRestart(t *testing.T) {
	coreArms.Lock()
	coreArms.loaded, coreArms.m = false, map[string]*coreArm{}
	coreArms.Unlock()
	oldExec := coreArmExec
	t.Cleanup(func() {
		coreArmExec = oldExec
		coreArms.Lock()
		coreArms.loaded, coreArms.m = false, map[string]*coreArm{}
		coreArms.Unlock()
	})
	poll := "pid=4242\nlimit=unlimited:unlimited\ncorefile=0\nnow=1797930000\n"
	coreArmExec = func(a *App, ctx context.Context, stackID int64, nodeID, script string, tools bool, timeout time.Duration) (string, error) {
		if strings.Contains(script, "echo \"armed=1\"") {
			return "pid=4242\npattern=|/usr/lib/systemd/systemd-coredump %P\nlimit_before=unlimited:unlimited\nlimit=unlimited:unlimited\nunit=mysql.service\ncorefile=0\npending=a marked core-file line under [mysqld] in /etc/my.cnf turns it on when mysqld next restarts\npattern_now=|/usr/lib/systemd/systemd-coredump %P\narmed=1\n", nil
		}
		return poll, nil
	}
	app := &App{}
	x := &coreArm{StackID: 3, NodeID: "pxc-2", Label: "pxc-2", Engine: "mysql", VM: true}
	if err := app.coreArmNode(context.Background(), x); err != nil {
		t.Fatal(err)
	}
	app.coreArmPollAll(context.Background())
	if v := coreArmView(3, "pxc-2"); v == nil || v.Ready || len(v.Warnings) != 1 || len(v.Pending) != 1 {
		t.Fatalf("before the restart: %+v", v)
	}
	poll = "pid=5151\nlimit=unlimited:unlimited\ncorefile=1\nnow=1797930100\nlastexit=clean\n"
	var bells []string
	oldNotify := coreArmNotify
	t.Cleanup(func() { coreArmNotify = oldNotify })
	coreArmNotify = func(a *App, stackID int64, severity, title, body, nodeID string) { bells = append(bells, title) }
	for i := 0; i < coreArmNoCorePolls+3; i++ {
		app.coreArmPollAll(context.Background())
	}
	if v := coreArmView(3, "pxc-2"); v == nil || !v.Ready || len(v.Warnings) != 0 || len(v.Pending) != 0 || !strings.Contains(v.Restarted, "someone asked for") {
		t.Fatalf("after the restart: %+v", v)
	}
	if len(bells) != 0 {
		t.Errorf("a restart someone asked for rang the bell: %q", bells)
	}
}
