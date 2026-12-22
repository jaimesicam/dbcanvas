package main

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// B5 / P-2 / PXC 1-2: readers run in batch gdbs on exactly their core; cheap ones share a gdb;
// a reader's budget starts with the reader (alarm set just before its script).
func TestCoreBatchStepsAndCommand(t *testing.T) {
	reg, err := coreReaders()
	if err != nil || reg == nil {
		t.Skip("no registry")
	}
	rds := []*coreReader{reg.get("any.process"), reg.get("any.threads")}
	steps := coreBatchSteps(rds, map[string]string{"DBC_BESIDE": "/coredumps/c.beside"})
	j := strings.Join(steps, "\n")
	for _, want := range []string{"@@DBC_START any.process", "_dbc_signal.alarm(60)", "-x\n/var/tmp/.dbc-reader-any.threads.py",
		`DBC_BESIDE = "/coredumps/c.beside"`, "_dbc_signal.alarm(0)"} {
		if !strings.Contains(j, want) {
			t.Errorf("steps lack %q:\n%s", want, j)
		}
	}
	if strings.Index(j, "any.process") > strings.Index(j, "any.threads") {
		t.Error("order kept")
	}
	cmd := coreGDBOpts{}.BatchCommandSteps("/usr/sbin/mysqld", "/coredumps/core.1", "/coredumps/x/libs", "/coredumps/x/libs/usr/lib64", steps)
	for _, want := range []string{"exec gdb -q -batch -nx", "'set sysroot /coredumps/x/libs'", "/usr/sbin/mysqld /coredumps/core.1\n", "ulimit -v"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("command lacks %q:\n%s", want, cmd)
		}
	}
	if _, err := exec.LookPath("bash"); err == nil {
		c := exec.Command("bash", "-n")
		c.Stdin = strings.NewReader(cmd)
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("does not parse: %v %s", err, out)
		}
	}
	if coreLastStarted("x\n@@DBC_START any.process\nwarn\n@@DBC_START any.threads\nAlarm clock\n") != "any.threads" {
		t.Error("last started")
	}
}

func TestCoreRunManyBatchesAndBudget(t *testing.T) {
	dir := t.TempDir()
	old := coreReaderCacheDir
	coreReaderCacheDir = func() string { return dir }
	defer func() { coreReaderCacheDir = old }()
	reg, err := coreReaders()
	if err != nil || reg == nil || reg.get("postgres.wal") == nil {
		t.Skip("no registry")
	}
	cs := &coreRunState{id: coreID{StackID: 1, NodeID: "n", Core: "core.2"}, buildID: "b", runs: map[string]*coreRun{}, vars: map[string]map[string]string{}}
	var calls [][]string
	line := func(rid string) string {
		return "<<DBCANVAS " + rid + `>> {"reader":"` + rid + `","v":1,"ok":true}` + "\n"
	}
	cs.many = func(ctx context.Context, rds []*coreReader, vars map[string]string) (string, string, error) {
		var ids []string
		for _, r := range rds {
			ids = append(ids, r.ID)
		}
		calls = append(calls, ids)
		// the first batch: any.process prints, any.threads overruns, any.fds never starts
		if len(calls) == 1 {
			return "load noise\n" + line("any.process"), "any.threads", nil
		}
		out := ""
		for _, id := range ids {
			out += line(id)
		}
		return out, "", nil
	}
	drained := make(chan struct{}, 8)
	cs.idle = func() { drained <- struct{}{} }
	cs.enqueue([]string{"any.process", "any.threads", "any.fds", "postgres.wal"}, nil)
	<-drained
	// one gdb for the four cheap readers; the two that never started then run alone
	if len(calls) != 3 || strings.Join(calls[0], ",") != "any.process,any.threads,any.fds,postgres.wal" ||
		strings.Join(calls[1], ",") != "any.fds" || strings.Join(calls[2], ",") != "postgres.wal" {
		t.Fatalf("batches: %v", calls)
	}
	st := func(rid string) *coreRun { cs.mu.Lock(); defer cs.mu.Unlock(); return cs.runs[rid] }
	if st("any.process").State != "done" || st("any.fds").State != "done" || st("postgres.wal").State != "done" {
		t.Fatalf("states: %+v %+v %+v", st("any.process"), st("any.fds"), st("postgres.wal"))
	}
	if r := st("any.threads"); r.State != "failed" || !strings.Contains(r.Error, "load time not counted") {
		t.Fatalf("overrun: %+v", r)
	}
	if len(cs.solo) != 0 {
		t.Errorf("solo marks are cleared after the solo run: %v", cs.solo)
	}
}
