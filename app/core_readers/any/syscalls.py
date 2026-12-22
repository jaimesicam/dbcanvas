# any.syscalls: every thread inside a system call: which call (x86-64 orig_rax, arm64 x8) and
# its arguments (x86-64 rdi rsi rdx r10 r8 r9, arm64 x0..x5): the fd, length and offset of file
# I/O, openat's path, futex address and deadline. Threads blocked on a file contribute "disk"
# edges to the wait graph (node obj:fd N, named when the fd's file is known).
# arm64 crash cores: x0 is both the first argument and the return value and orig_x0 is not
# saved, so the fd of a call cut short by the crash is lost (x1..x5 survive); the exact x0 is
# taken from /proc/PID/task/TID/syscall beside the core when it was collected.
# Absolute deadlines of sleeping threads are upper bounds of the core's "now" (time).
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' [-ex 'py DBC_BESIDE="dir"'] -x syscalls.py BINARY CORE
# @@LIB@@


def main(env):
    mach, thr = core_threads()
    order = core_info()["thread_order"]
    fds, fd_src = beside_fds()
    tsc, tsc_src = beside_task_syscalls()
    if fds: env.note("fd names from beside the core: %s" % fd_src)
    else: env.field("fd_names", "absent", fd_src)
    rows = []; counts = {}; lost = 0
    for l in order:
        t = dict(thr[l])
        st = syscall_state(mach, t["pc"])
        if not st: continue
        src = "registers"
        d = decode_syscall(mach, t, st)
        if not d["fd_reliable"] and tsc and l in tsc and tsc[l].get("args") and tsc[l]["nr"] == t["nr"]:
            t2 = dict(t); t2["args"] = tsc[l]["args"]; t2["synth"] = True
            d = decode_syscall(mach, t2, st); src = "/proc/PID/task/TID/syscall beside the core"
        d["state"] = st
        if t.get("synth") and src == "registers":
            src = "/proc/PID/task/TID/syscall (thread did not stop; registers synthesized by the core writer)"
            env.field("registers:%d" % l, "inferred", src)
        counts[d["name"]] = counts.get(d["name"], 0) + 1
        target = fds.get(d["fd"]) if (fds and d.get("fd") is not None) else None
        if d.get("fd") is None and d["name"] in FD_ARG0: lost += 1
        row = {"lwp": l, "call": d["name"], "args": d["args_text"], "fd": d.get("fd"), "file": target or "",
               "state": "blocked or just returned" if st == "in" else "interrupted, will restart", "source": src,
               "caveat": d.get("caveat", "")}
        rows.append(row)
        # ---- graph
        fd = d.get("fd"); nm = d["name"]
        kind = None
        if nm in ("openat", "open") and d.get("path"):
            to = env.node("file:%s" % d["path"], "file", d["path"], sub="being opened")
            kind = "disk"
        elif fd is not None and nm in FD_ARG0 and (d["kind"] in ("disk", "rw")):
            fk = fd_kind(target) if target else None
            if d["kind"] == "disk" or fk in ("file", "deleted-file"):
                kind = "disk"
            elif nm in ("write", "writev", "sendfile") and fk in ("pipe", "device", None):
                kind = "syscall"   # a writer blocked on a full pipe / device / unknown fd; a reader there is usually idle
            if kind:
                to = env.node("obj:fd %d" % fd, "file" if kind == "disk" else "object", target or "fd %d" % fd, sub="fd %d" % fd)
        if kind:
            env.node("thread:%d" % l, "thread", "LWP %d" % l, lwp=l, doing="%s(%s)" % (nm, d["args_text"]))
            env.edge("thread:%d" % l, to, kind, "%s(%s)%s" % (nm, d["args_text"], (" = " + target) if target else ""), None)
    env.section_table("Threads in a system call", [("lwp", "LWP"), ("call", "Call"), ("args", "Arguments"), ("fd", "fd"),
                                                   ("file", "File (beside the core)"), ("state", "pc"), ("source", "Arguments from"),
                                                   ("caveat", "Caveat")], rows)
    env.section_kv("Summary", [("Threads", len(order)), ("In a system call", len(rows)),
                               ("By call", ", ".join("%s %d" % kv for kv in sorted(counts.items(), key=lambda kv: -kv[1])) or "none"),
                               ("fd lost from the registers", lost if mach == EM_AARCH64 else 0,
                                "read" if mach != EM_AARCH64 else "inferred",
                                "arm64: x0 holds the return value once the call was cut short; orig_x0 is not in a core" if lost else None)])
    env.fact("syscalls", counts)
    # ---- time: pending absolute deadlines are upper bounds of now
    mono, real = deadlines(mach, thr)
    if real:
        v, l, what = real[0]
        env.time("upper", v, "earliest pending CLOCK_REALTIME deadline: LWP %d, %s" % (l, what))
    clk = {}
    if mono: clk["monotonic_upper"] = mono[0][0]; clk["monotonic_upper_lwp"] = mono[0][1]
    if real: clk["realtime_upper"] = real[0][0]; clk["realtime_upper_lwp"] = real[0][1]
    if clk: env.fact("clock", clk)
    drows = [{"clock": "monotonic", "deadline": "%.6f" % v, "lwp": l, "what": w} for v, l, w in mono[:8]] + \
            [{"clock": "realtime", "deadline": iso_ms(v), "lwp": l, "what": w} for v, l, w in real[:8]]
    if drows:
        env.section_table("Pending deadlines (upper bounds of now)", [("clock", "Clock"), ("deadline", "Deadline"), ("lwp", "LWP"), ("what", "From")], drows)


run_reader("any.syscalls", main)
