package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
)

// corereaders_batch.go — readers run as their own `gdb -batch` on the analysis client.
//
// The interactive MI session (gdbsess.go) is for the Stack tab only. In it the same reader script
// ran 3-17x slower than in a batch gdb (MySQL test 2026-12-22: mysql.mdl 37.7 s against 2.8 s;
// mysql.sessions 50.5 s against 2.9 s, so it was cut off), it could hold only one core (a second
// core's readers failed "another core is open"), and the console stream turned non-ASCII output
// into octal escapes. A batch gdb opens exactly the requested core, with the preparation's rules
// (coreGDBOptsFor: debug directory, symbols only, type donor, facts), the memory cap, the warm
// index cache, and one reader gdb per client at a time (coreGDBAcquire).
//
// Several cheap readers share one gdb, so the load (seconds to tens of seconds with MySQL's debug
// files) is paid once; each still prints its own line. A reader's budget counts from its own
// start, not from gdb's start: `python signal.alarm(N)` is set just before each script, and gdb is
// ended by SIGALRM only when that reader overruns. The load has its own allowance (gdbLoadTimeout).

// coreManyRunner runs readers, in order, in one gdb and returns its whole output; stopped is the
// id of the reader whose budget ran out ("" when none did).
type coreManyRunner func(ctx context.Context, rds []*coreReader, vars map[string]string) (out string, stopped string, err error)

// coreBatchMax is how many readers share one gdb: only cheap ones are grouped.
const coreBatchMax = 8

// coreBatchSteps are the gdb arguments that run the scripts, each with its variables and its
// alarm. Scripts are staged as coreReaderStage/coreStagedName(rid).
func coreBatchSteps(rds []*coreReader, vars map[string]string) []string {
	steps := []string{"-ex", "python import signal as _dbc_signal, sys as _dbc_sys"}
	for _, rd := range rds {
		secs := int(coreReaderTimeout(rd.Cost).Seconds())
		steps = append(steps,
			"-ex", pyAssignments(vars),
			// a marker on stderr says which reader started, so an alarm is pinned on the right one
			"-ex", fmt.Sprintf("python _dbc_sys.stderr.write('@@DBC_START %s\\n'); _dbc_sys.stderr.flush(); _dbc_signal.alarm(%d)", rd.ID, secs),
			"-x", coreReaderStage+"/"+coreStagedName(rd.ID))
	}
	return append(steps, "-ex", "python _dbc_signal.alarm(0)")
}

// BatchCommandSteps is BatchCommand with free arguments in place of the one script, plus the
// sysroot and library path of a collected core.
func (o coreGDBOpts) BatchCommandSteps(binary, core, sysroot, solib string, steps []string) string {
	var b strings.Builder
	b.WriteString(coreGDBShellPrefix)
	b.WriteString("exec gdb -q -batch -nx")
	args := o.InitArgs()
	if sysroot != "" {
		args = append(args, "-iex", "set sysroot "+sysroot)
	}
	if solib != "" {
		args = append(args, "-iex", "set solib-search-path "+solib)
	}
	args = append(args, "-ex", "set pagination off", "-ex", "set print object off", "-ex", "set width 0")
	for _, a := range append(args, steps...) {
		b.WriteString(" " + gdbShellArg(a))
	}
	b.WriteString(" " + gdbShellArg(binary) + " " + gdbShellArg(core) + "\n")
	return b.String()
}

// coreLastStarted is the last reader whose start marker gdb printed.
func coreLastStarted(stderr string) string {
	last := ""
	for _, ln := range strings.Split(stderr, "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(ln), "@@DBC_START "); ok {
			last = strings.TrimSpace(r)
		}
	}
	return last
}

// coreRunBatch is the real coreManyRunner for one core on one analysis client.
func (a *App) coreRunBatch(tgt gdbTarget, core string) coreManyRunner {
	return func(ctx context.Context, rds []*coreReader, vars map[string]string) (string, string, error) {
		ctx = withEngine(ctx, a.depEngine(Stack{ID: tgt.StackID}, tgt.NodeID))
		if err := gdbSafeCoreName(core); err != nil {
			return "", "", err
		}
		if tgt.Binary == "" {
			return "", "", fmt.Errorf("no server binary was found on this node: the debug symbols did not install")
		}
		cp := coreClientPath(core)
		if r, err := a.engCtx(ctx).Exec(ctx, tgt.ContainerID, []string{"sh", "-c", `[ -r "$1" ]`, "sh", cp}, nil); err == nil && r.Code != 0 {
			return "", "", fmt.Errorf("the core %s is not on the analysis client (deleted, or not collected yet)", core)
		}
		for _, rd := range rds {
			if err := a.engCtx(ctx).CopyFile(ctx, tgt.ContainerID, coreReaderStage, coreStagedName(rd.ID), 0o644, []byte(rd.body)); err != nil {
				return "", "", fmt.Errorf("stage the reader on the node: %w", err)
			}
		}
		vars = a.coreReaderVars(ctx, tgt, core, vars)
		o := coreGDBOptsFor(tgt, core)
		o.VMemGB = coreReaderVMemGB(tgt)
		cmd := o.BatchCommandSteps(tgt.Binary, cp, a.gdbSysroot(ctx, tgt.ContainerID), a.gdbSolibPath(ctx, tgt.ContainerID), coreBatchSteps(rds, vars))
		release, err := coreGDBAcquire(ctx, tgt.ContainerID)
		if err != nil {
			return "", "", fmt.Errorf("wait for the analysis client's gdb: %w", err)
		}
		defer release()
		env := o.Env()
		for k, v := range vars {
			if coreVarName.MatchString(k) {
				env = append(env, k+"="+v)
			}
		}
		res, err := a.engCtx(ctx).Exec(ctx, tgt.ContainerID, []string{"sh", "-c", cmd}, env)
		if err != nil {
			if ctx.Err() != nil {
				// the exec's context ended: stop the gdb it left behind on the client
				kctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
				_, _ = a.engCtx(kctx).Exec(kctx, tgt.ContainerID, []string{"sh", "-c",
					`pkill -f 'gdb -q -batch -nx.*[d]bc-reader-' 2>/dev/null; exit 0`}, nil)
				cancel()
			}
			return "", "", err
		}
		stopped := ""
		if res.Code == 128+14 || strings.Contains(res.Stderr, "Alarm clock") {
			stopped = coreLastStarted(res.Stderr)
		}
		if why := coreReaderOOM(tgt, res, o.vmemKB()); why != "" && stopped == "" {
			res.Stderr = strings.TrimSpace(res.Stderr) + "\n" + coreOOMMark + why
		}
		out := res.Stdout
		if t := strings.TrimSpace(res.Stderr); t != "" {
			out += "\n" + t
		}
		if strings.TrimSpace(out) == "" {
			out = fmt.Sprintf("gdb ended with status %d and printed nothing", res.Code)
		}
		return out, stopped, nil
	}
}

// coreBatchable: a reader that may share a gdb with others (cheap ones).
func coreBatchable(rd *coreReader) bool { return rd != nil && rd.Cost == "seconds" }

// takeBatch pops the next readers to run together: the head of the queue, and after it, while
// the head is cheap, the following cheap readers with the same variables. Caller holds cs.mu.
func (cs *coreRunState) takeBatch(reg *coreRegistry) ([]string, map[string]string) {
	rid := cs.queue[0]
	cs.queue = cs.queue[1:]
	vars := cs.vars[rid]
	delete(cs.vars, rid)
	ids := []string{rid}
	if reg == nil || !coreBatchable(reg.get(rid)) || cs.solo[rid] {
		return ids, vars
	}
	for len(cs.queue) > 0 && len(ids) < coreBatchMax {
		n := cs.queue[0]
		if !coreBatchable(reg.get(n)) || cs.solo[n] || !reflect.DeepEqual(cs.vars[n], vars) {
			break
		}
		cs.queue = cs.queue[1:]
		delete(cs.vars, n)
		ids = append(ids, n)
	}
	return ids, vars
}

// runMany runs readers in one gdb through cs.many and records each one's result.
func (cs *coreRunState) runMany(rids []string, vars map[string]string, run coreManyRunner) {
	reg, _ := coreReaders()
	var rds []*coreReader
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	budget := gdbLoadTimeout
	cs.mu.Lock()
	for _, rid := range rids {
		var rd *coreReader
		if reg != nil {
			rd = reg.get(rid)
		}
		if rd == nil {
			cs.runs[rid] = &coreRun{State: "failed", Error: "no such reader"}
			continue
		}
		rds = append(rds, rd)
		budget += coreReaderTimeout(rd.Cost)
		cs.runs[rid] = cs.keepResult(&coreRun{State: "running", cancel: cancel}, rid)
	}
	cs.mu.Unlock()
	if len(rds) == 0 {
		return
	}
	ctx, cancel2 := context.WithTimeout(ctx, budget)
	defer cancel2()
	start := time.Now()
	out, stopped, err := run(ctx, rds, vars)
	out, secs := coreTakeSecrets(out) // before anything reads or keeps the output (spec 12)
	took := time.Since(start).Milliseconds()
	now := time.Now()

	cs.mu.Lock()
	defer cs.mu.Unlock()
	var requeue []string
	pyFailed := coreGDBPythonFailed(out) || (err != nil && coreGDBPythonFailed(err.Error()))
	for _, rd := range rds {
		rid := rd.ID
		r := cs.runs[rid]
		why := ""
		if r != nil {
			why = r.why
		}
		var env *coreEnvelope
		var raw json.RawMessage
		perr := err
		if perr == nil {
			env, raw, perr = parseCoreEnvelope(out, rid)
		}
		if perr == nil {
			delete(cs.pyRetry, rid)
			done := cs.adopt(rid, raw, now, true, true)
			if done == nil {
				cs.runs[rid] = &coreRun{State: "failed", Error: "unreadable envelope", At: &now}
				continue
			}
			if env.TookMs == 0 && len(rds) == 1 {
				done.TookMs = took
			}
			cs.writeCache(rid, done)
			if cs.secrets != nil {
				cs.secrets(rid, secs[rid])
			}
			if cs.store != nil {
				go cs.store(rid, raw)
			}
			continue
		}
		msg := perr.Error()
		state := "failed"
		if why == "" && !errors.Is(err, context.Canceled) && (pyFailed || coreGDBPythonFailed(msg)) && !cs.pyRetry[rid] {
			// gdb's Python did not start: the readers of that gdb are tried once more.
			if cs.pyRetry == nil {
				cs.pyRetry = map[string]bool{}
			}
			cs.pyRetry[rid] = true
			requeue = append(requeue, rid)
			cs.runs[rid] = cs.keepResult(&coreRun{State: "queued"}, rid)
			continue
		}
		delete(cs.pyRetry, rid)
		switch {
		case why != "":
			msg, state = why, "idle"
		case errors.Is(err, context.Canceled):
			msg, state = "cancelled with the readers that shared its gdb", "idle"
		case stopped == rid:
			msg = fmt.Sprintf("stopped after %s, the budget for a reader of cost %q (gdb's load time not counted)", coreReaderTimeout(rd.Cost), rd.Cost)
		case stopped != "" || (err == nil && len(rds) > 1):
			// it never ran (an earlier reader in the same gdb overran or ended it): run it alone
			if !cs.solo[rid] {
				if cs.solo == nil {
					cs.solo = map[string]bool{}
				}
				cs.solo[rid] = true
				requeue = append(requeue, rid)
				cs.runs[rid] = cs.keepResult(&coreRun{State: "queued"}, rid)
				continue
			}
		case coreOOMWhy(out) != "":
			msg = coreOOMWhy(out)
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			msg = "gdb did not finish loading the core and running the readers in " + budget.String()
		}
		cs.runs[rid] = cs.keepResult(&coreRun{State: state, Error: msg, TookMs: took, At: &now}, rid)
	}
	if len(rds) == 1 {
		delete(cs.solo, rds[0].ID)
	}
	if len(requeue) > 0 {
		cs.queue = append(requeue, cs.queue...)
		for _, rid := range requeue {
			cs.vars[rid] = vars
		}
	}
}

// DELETE /api/stacks/{id}/nodes/{nid}/gdb/session closes the interactive session, whoever opened it.
func (a *App) handleGDBSessionClose(w http.ResponseWriter, r *http.Request) {
	tgt, ok := a.gdbContext(w, r)
	if !ok {
		return
	}
	v, ok := a.gdbSessions.Load(tgt.key())
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"closed": false, "why": "no session is open on this node"})
		return
	}
	v.(*gdbSession).teardown("closed through the API")
	writeJSON(w, http.StatusOK, map[string]any{"closed": true})
}
