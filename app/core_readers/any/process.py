# any.process: the process this core is of. The signal with its code and sender (kill from whom,
# fault address), whether a crash or a live snapshot (gcore / no-stop writer) wrote it, pid, ppid,
# uid, the executable and the full command line (masked), glibc's assertion text when abort()
# came from assert().
# From the core's own notes (NT_PRPSINFO, NT_SIGINFO, NT_PRSTATUS, NT_AUXV, NT_FILE) and the
# initial stack: needs no symbols. The assertion text needs libc's symbol table (__abort_msg).
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x process.py BINARY CORE
# @@LIB@@
import os, re


def assertion_text():
    """glibc __abort_msg → {text, file, line, function, expr} or None"""
    a = None
    try:
        a = int(ev("(unsigned long)&__abort_msg"))
    except Exception:
        a = sym_addr("__abort_msg")
    if not a: return None, "no __abort_msg symbol"
    p = u64(a)
    if not p: return None, "__abort_msg is NULL: abort() was not called by assert() or a glibc check"
    n = u32(p)
    txt = rd(p + 4, max(0, min(n - 4, 4096))).split(b"\0", 1)[0].decode("utf-8", "replace").strip() if n > 4 else cstr(p + 4, 4096).strip()
    d = {"text": txt}
    m = re.match(r"^(?:(.*?): )?(.+?):(\d+): (?:(.+?): )?Assertion `(.*)' failed\.?$", txt, re.S)
    if m:
        d.update(file=m.group(2), line=int(m.group(3)), function=m.group(4) or "", expr=m.group(5))
    return d, None


def main(env):
    ci = core_info()
    ps = ci.get("prpsinfo") or {}; si = ci.get("siginfo") or {}
    thr = ci["threads"]; order = ci["thread_order"]
    env.fact("arch", ci["arch"])
    pid = ps.get("pid") or (order[0] if order else None)
    # -------- signal
    sig_threads = [(l, thr[l]["sig"]) for l in order if thr[l].get("sig")]
    items = []
    gstop = si.get("no") == 19 and not [x for x in sig_threads if x[1] not in (19,)]
    if gstop and si.get("code") in (0x80, 0):
        items.append(("Signal", "none: SIGSTOP in NT_SIGINFO is the stop of the tool that wrote this live core (gcore)", "inferred"))
        env.field("signal", "inferred", "SIGSTOP with SI_KERNEL/SI_USER: the writer's stop, not a signal the process received")
    elif si.get("no"):
        sig = {"no": si["no"], "name": si["name"], "code": si["code"], "code_name": si["code_name"]}
        if "sender_pid" in si:
            sig["sender_pid"] = si["sender_pid"]; sig["sender_uid"] = si["sender_uid"]
            sig["self"] = (si["sender_pid"] == pid)
        if "addr" in si: sig["addr"] = "0x%x" % si["addr"]
        if sig_threads: sig["lwp"] = sig_threads[0][0]
        # a crash handler that re-raises (Valkey's) makes every signal "sent by itself"; the server's
        # own crash report in the journal beside the core names the real sender
        if sig.get("self") and si.get("code", 1) <= 0:
            try:
                kb, src = beside_killed_by(pid)
            except Exception:
                kb, src = None, ""
            try:
                tb, _ = beside_taken_by()
            except Exception:
                tb = None
            try:
                cname = core_path()
            except Exception:
                cname = None
            if taken_by_dbcanvas(tb, pid, None, cname) and isinstance(tb.get("sender"), int):
                # DBCanvas sent the abort (its take record): the server's handler re-raised it
                kb, src = (tb["sender"], 0, "DBCanvas took this core: kill -ABRT %d" % pid), "taken-by.txt"
                sig["sender_name"] = "DBCanvas, the abort take"
            if kb and kb[0] != pid:
                sig.update({"sender_pid": kb[0], "self": False, "sender_source": "%s: %s" % (src, kb[2][-160:])})
                if kb[1] is not None: sig["sender_uid"] = kb[1]
                si = dict(si, sender_pid=kb[0], sender_uid=kb[1] if kb[1] is not None else si.get("sender_uid", 0))
        if not sig.get("self") and "sender_pid" in sig and not sig.get("sender_name"):
            # a real kill from another process (PostgreSQL's backends keep the sender): DBCanvas's own
            # take when its record beside the core names this pid and that sender
            try:
                tb, _ = beside_taken_by()
            except Exception:
                tb = None
            try:
                cname = core_path()
            except Exception:
                cname = None
            if taken_by_dbcanvas(tb, pid, sig["sender_pid"], cname):
                sig["sender_name"] = "DBCanvas, the abort take"
        env.fact("signal", sig)
        items.append(("Signal", "%d %s" % (si["no"], si["name"])))
        items.append(("Signal code", "%s (%d)" % (si["code_name"], si["code"])))
        if "sender_pid" in si:
            who = "this process itself (raise/abort/tgkill)" if sig.get("self") else "another process"
            if sig.get("sender_name") and not sig.get("self"): who = "another process: " + sig["sender_name"]
            if sig.get("sender_source"):
                items.append(("Sent by", "pid %d uid %s: another process (the core says this process itself: its crash handler re-raised)" % (si["sender_pid"], si["sender_uid"]),
                              "read", sig["sender_source"]))
            else:
                items.append(("Sent by", "pid %d uid %d: %s" % (si["sender_pid"], si["sender_uid"], who)))
        elif si["code"] == 0x80:
            items.append(("Sent by", "the kernel (SI_KERNEL)"))
        elif si["code"] > 0 and si["no"] in FAULT_SIGNALS:
            items.append(("Sent by", "the kernel: a fault in this process (%s)" % si["code_name"]))
        if "addr" in si: items.append(("Fault address", "0x%x" % si["addr"]))
        if sig_threads: items.append(("Thread that took it", "LWP %d" % sig_threads[0][0]))
        env.field("signal", "read", "NT_SIGINFO")
    else:
        why = "the core writer's NT_SIGINFO notes carry no signal (si_signo 0)" if ci.get("dbcanvas") else "no NT_SIGINFO note in the core"
        items.append(("Signal", "none" if ci.get("dbcanvas") else None, "read" if ci.get("dbcanvas") else "absent", why))
        env.field("signal", "read" if ci.get("dbcanvas") else "absent", why)
    # -------- crash or snapshot
    meta = ci.get("dbcanvas")
    if meta:
        written = "a live snapshot by the DBCanvas core writer (%s of %s threads stopped)" % (meta.get("stopped"), meta.get("threads"))
        hint = "snapshot"
        if meta.get("at"):
            env.time("point", float(meta["at"]), "the DBCanvas core writer's wall clock when it stopped the process")
        env.fact("writer", meta)
    elif sig_threads and si.get("no") not in (None, 0, 19):
        written = "a crash: a fatal signal was being delivered (kernel core, or a core taken at the signal)"
        no = si.get("no") or sig_threads[0][1]
        if no == 6 and si.get("sender_pid") == pid: hint = "crash"   # abort(): the verdict decides assertion / hang-abort
        elif no in (9, 15) and not si.get("self", True): hint = "killed"
        else: hint = "crash"
    else:
        written = "a live snapshot (gcore or a no-stop core writer): no thread carries a fatal signal"
        hint = "snapshot"
    env.fact("kind_hint", hint)
    items.append(("Written by", written, "read" if meta else "inferred", "the core's DBCANVAS note" if meta else "from NT_PRSTATUS pr_cursig and NT_SIGINFO"))
    if meta and meta.get("at"): items.append(("Taken at", iso_ms(float(meta["at"]))))
    synth = [l for l in order if thr[l].get("synth")]
    if synth:
        items.append(("Threads not stopped", "%d thread(s) (LWP %s) did not stop: registers synthesized from /proc/PID/task/TID/syscall "
                      "(call, arguments, sp, pc only)" % (len(synth), ", ".join(str(x) for x in synth)), "inferred"))
        env.fact("synthesized_threads", synth)
    # -------- process identity
    exe = None
    for k, v in ci.get("auxv", []):
        if k == 31:  # AT_EXECFN
            exe = cstr(v, 4096) or None
    nt_exe = ci["files"][0][3] if ci.get("files") else None
    if nt_exe and (not exe or (not exe.startswith("/") and os.path.basename(nt_exe) == os.path.basename(exe))):
        exe = nt_exe   # AT_EXECFN is what execve was given (may be relative); NT_FILE has the full path
    exe = exe or program_path()
    argv, envp = (None, None)
    try:
        execfn = dict(ci.get("auxv", [])).get(31)
        argv, envp = argv_from_stack(rd, execfn, ci.get("auxv_raw"))
    except Exception as ex:
        env.error("initial stack: %s" % dbc_errtext(ex))
    if argv:
        cmd = " ".join(mask_argv(argv)); cmd_state = ("read", "argv from the initial stack")
    elif ps.get("psargs"):
        cmd = " ".join(mask_argv(ps["psargs"].split())); cmd_state = ("read", "NT_PRPSINFO pr_psargs: the first 80 bytes only")
    else:
        cmd = None; cmd_state = ("absent", "no NT_PRPSINFO and the initial stack is not in the core")
    env.field("cmdline", *cmd_state)
    proc = {"exe": exe, "pid": pid, "ppid": ps.get("ppid"), "uid": ps.get("uid"), "gid": ps.get("gid"),
            "cmdline": cmd, "start_ts": None, "threads": len(order), "comm": ps.get("fname")}
    env.fact("process", proc)
    env.field("start_ts", "absent", "a core holds no process start time (it is in /proc/PID/stat, beside the core when collected)")
    items += [("Executable", exe, "read" if exe else "absent", None if exe else "no AT_EXECFN / NT_FILE"),
              ("Command line", cmd, cmd_state[0], cmd_state[1] if cmd_state[0] != "read" or "80" in cmd_state[1] else None),
              ("pid / ppid", "%s / %s" % (pid, ps.get("ppid")), "read" if ps else "inferred", None if ps else "pid = first thread's LWP (no NT_PRPSINFO)"),
              ("uid / gid", "%s / %s" % (ps.get("uid"), ps.get("gid")) if ps else None, "read" if ps else "absent", None if ps else "no NT_PRPSINFO"),
              ("Process state at the dump", ps.get("state") or None, "read" if ps else "absent"),
              ("Threads", len(order)),
              ("Architecture", ci["arch"]),
              ("Environment", "%d variables (in the core's initial stack; not listed here)" % len(envp) if envp is not None else None,
               "read" if envp is not None else "absent", None if envp is not None else "initial stack not found"),
              ("Process start", None, "absent", "not in a core")]
    env.section_kv("Process", items)
    # -------- assertion
    try:
        ad, why = assertion_text()
        if ad:
            env.fact("assertion", ad); env.text("glibc assertion message (__abort_msg)", ad["text"])
            env.field("assertion", "read", "__abort_msg")
        else:
            env.field("assertion", "absent", why)
    except Exception as ex:
        env.field("assertion", "absent", dbc_errtext(ex))
    # -------- time: the core file cannot be older than its contents
    try:
        cp = core_path()
        sdc = systemd_core_upper(cp)
        if sdc:
            # a collected copy's mtime is when it was copied; systemd-coredump's name keeps the crash time
            env.time("upper", sdc[0], "systemd-coredump's timestamp in the file name (%s%s)" % (
                os.path.basename(cp), "; whole seconds, so up to 1 s later" if sdc[1] else ""))
        else:
            st = os.stat(cp)
            env.time("upper", st.st_mtime, "the core file's modification time (%s): written at or after the moment it shows" % os.path.basename(cp))
    except Exception as ex:
        env.note("core file time: %s" % dbc_errtext(ex))
    # -------- mapped files summary
    if ci.get("files"):
        libs = sorted(set(os.path.basename(f[3]) for f in ci["files"] if ".so" in f[3]))
        env.note("NT_FILE: %d file mappings, %d shared objects" % (len(ci["files"]), len(libs)))
    if sig_threads and hint != "snapshot":
        l = sig_threads[0][0]
        env.node("thread:%d" % l, "thread", "LWP %d" % l, sub="took %s" % (si.get("name") or sig_name(sig_threads[0][1])), lwp=l)


run_reader("any.process", main)
