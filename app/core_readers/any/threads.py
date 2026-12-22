# any.threads: every thread with its LWP, state class (running, mutex, rwlock, condition, read,
# write, fsync, open, network, poll, sleep, aio, …), top frame and top frame in the program itself,
# and the stacks grouped (identical stacks counted once). Stacks are unwound from the symbol table
# by a second small gdb without debug information (seconds, little memory: with a 2 GB debug file
# gdb's own unwinder took minutes and was killed for memory in the lab); DBC_UNWIND=gdb uses
# gdb's unwinder in this session instead.
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x threads.py BINARY CORE
# @@LIB@@


def main(env):
    mach, thr = core_threads()
    order = core_info()["thread_order"]
    stacks, how = all_stacks()
    env.note("stacks: " + how)
    env.field("stacks", "read", how)
    rows = []; groups = {}; by_state = {}
    for l in order:
        t = thr[l]; fr = stacks.get(l, [])
        names = frame_names(fr)
        sc = None
        try:
            sc = thread_syscall(t=t)
        except Exception as ex:
            env.error("LWP %d registers: %s" % (l, dbc_errtext(ex)))
        stc = thread_state(names, sc)
        by_state[stc] = by_state.get(stc, 0) + 1
        own = top_own_frame(fr)
        top = names[0] if names else "??"
        doing = ("%s(%s)" % (sc["name"], sc["args_text"])) if sc else "running in %s" % top
        rows.append({"lwp": l, "state": stc, "top": top, "own": own, "syscall": sc["name"] if sc else "",
                     "signal": sig_name(t["sig"]) if t.get("sig") else "", "frames": len(fr),
                     "regs": "inferred: synthesized from /proc/PID/task/TID/syscall" if t.get("synth") else "read"})
        key = tuple(names)
        g = groups.setdefault(key, {"lwps": [], "state": stc, "own": own, "frames": fr})
        g["lwps"].append(l)
        env.node("thread:%d" % l, "thread", "LWP %d" % l, sub=own, lwp=l, doing=doing, state=stc,
                 regs="inferred" if t.get("synth") else None)
        if t.get("synth"): env.field("registers:%d" % l, "inferred", "thread did not stop: registers synthesized from /proc/PID/task/TID/syscall")
    for f, t, k, o in frame_edges(dict((l, frame_names(stacks.get(l, []))) for l in order)):
        env.edge("thread:%d" % f, "thread:%d" % t, k, o, None)
    env.section_table("Threads", [("lwp", "LWP"), ("state", "State"), ("top", "Top frame"), ("own", "Top frame in the program"),
                                  ("syscall", "System call"), ("signal", "Signal"), ("frames", "Frames"),
                                  ("regs", "Registers")], rows)
    grows = []
    for i, (key, g) in enumerate(sorted(groups.items(), key=lambda kv: (-len(kv[1]["lwps"]), kv[1]["lwps"][0]))):
        st = " < ".join("%s%s" % (f[0], ("@" + f[1]) if f[1] else "") for f in g["frames"][:40])
        ls = g["lwps"]
        grows.append({"group": i + 1, "threads": len(ls), "lwps": ", ".join(str(x) for x in ls[:20]) + (" …" if len(ls) > 20 else ""),
                      "state": g["state"], "own": g["own"], "stack": st})
    env.section_table("Stacks, grouped (innermost first)", [("group", "#"), ("threads", "Threads"), ("lwps", "LWPs"), ("state", "State"),
                                                          ("own", "Top frame in the program"), ("stack", "Stack")], grows)
    env.fact("threads", {"count": len(order), "by_state": by_state, "groups": len(groups)})
    if not any(fr for fr in stacks.values()):
        env.ok = False; env.error("no stack could be unwound")


run_reader("any.threads", main)
