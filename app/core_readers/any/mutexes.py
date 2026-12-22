# any.mutexes: each thread blocked in pthread_mutex_lock / pthread_rwlock_*: the lock's address
# (the futex address, x86-64 rdi / arm64 x0), its name from the symbol table, and its owner LWP
# from glibc's own fields (mutex __data.__owner at +8; rwlock __cur_writer). Contributes "mutex"
# and "rwlock" edges thread → obj:mutex 0x… and "holds" edges owner → obj:mutex 0x….
# arm64 crash cores lose x0; the mutex is then looked for among the thread's saved registers and
# top stack words (a word whose +8 holds an LWP of this core): marked inferred.
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x mutexes.py BINARY CORE
# @@LIB@@

OWNER_MASK = 0x3fffffff   # FUTEX_WAITERS / FUTEX_OWNER_DIED bits off


def mutex_owner(m):
    return i32(m + 8) & OWNER_MASK


def guess_mutex(t, lwps):
    """arm64 x0 lost: candidate mutex addresses among callee-saved registers and the top stack words"""
    cands = []
    regs = t.get("regs", {})
    for k in ["x%d" % i for i in range(19, 29)] + ["x%d" % i for i in range(0, 19)]:
        if k in regs: cands.append(regs[k])
    try:
        blob = rd(t["sp"], 512)
        cands += [struct.unpack_from("<Q", blob, i)[0] for i in range(0, 512, 8)]
    except Exception:
        pass
    for c in cands:
        if not c or c % 4: continue
        try:
            lk = i32(c); ow = mutex_owner(c)
        except Exception:
            continue
        if lk != 0 and ow in lwps and ow != t["lwp"]: return c
    return None


def rwlock_base(uaddr):
    """glibc ≥ 2.25 rwlock: a waiter sleeps on __readers (+0) or __writers_futex (+8) … the futex
    word decides; the lab used: base = uaddr − (12 if uaddr % 8 == 4 else 8) for the writer-wakeup
    futex. Returns candidates, nearest first."""
    return [uaddr, uaddr - 4, uaddr - 8, uaddr - 12]


def main(env):
    mach, thr = core_threads()
    order = core_info()["thread_order"]
    lwps = set(thr)
    stacks, how = all_stacks()
    env.note("stacks: " + how)
    rows = []; owners = {}
    for l in order:
        t = thr[l]; names = frame_names(stacks.get(l, []))
        sc = thread_syscall(t=t)
        if not sc or sc["kind"] != "futex": continue
        stc = thread_state(names, sc)
        if stc not in ("mutex", "rwlock"): continue
        ua = sc["futex"]["uaddr"]; state = "read"; why = "futex address from the registers"
        caller = top_own_frame(stacks.get(l, []))
        if stc == "mutex":
            m = ua
            if m is None:
                m = guess_mutex(t, lwps); state = "inferred"
                why = "x0 lost (arm64 crash core): a saved register / stack word whose +8 holds an LWP of this core"
            if m is None:
                rows.append({"lwp": l, "kind": "mutex", "lock": "?", "name": "", "owner": "", "caller": caller, "state": "absent",
                             "why": "the mutex address is not in the registers (arm64 crash core) and no candidate was found"})
                continue
            try:
                ow = mutex_owner(m); lockw = i32(m)
            except Exception as ex:
                rows.append({"lwp": l, "kind": "mutex", "lock": "0x%x" % m, "name": sym(m), "owner": "", "caller": caller,
                             "state": "absent", "why": "mutex memory not in the core: %s" % dbc_errtext(ex)}); continue
            name = sym(m) or "(heap) 0x%x" % m
            obj = env.node("obj:mutex 0x%x" % m, "object", name, sub="pthread mutex 0x%x" % m)
            env.node("thread:%d" % l, "thread", "LWP %d" % l, lwp=l, doing="pthread_mutex_lock(%s) in %s" % (name, caller))
            env.edge("thread:%d" % l, obj, "mutex", "pthread mutex %s" % name, None)
            if ow:
                env.node("thread:%d" % ow, "thread", "LWP %d" % ow, lwp=ow)
                env.holds("thread:%d" % ow, obj, "owns %s" % name)
                owners[ow] = owners.get(ow, 0) + 1
            rows.append({"lwp": l, "kind": "mutex", "lock": "0x%x" % m, "name": name, "owner": ow or "",
                         "caller": caller, "state": state, "why": why + ("; __lock %d" % lockw)})
        else:
            if ua is None:
                rows.append({"lwp": l, "kind": "rwlock", "lock": "?", "name": "", "owner": "", "caller": caller, "state": "absent",
                             "why": "x0 lost (arm64 crash core)"}); continue
            base = None; wr = 0
            for b in rwlock_base(ua):
                s = sym(b)
                if s and "+" not in s:
                    base = b; break
            if base is None: base = ua - (12 if ua % 8 == 4 else 8) if ua % 8 else ua
            try:
                wr = i32(base + 24) & OWNER_MASK      # __cur_writer (x86-64 and aarch64 glibc ≥ 2.25)
            except Exception:
                wr = 0
            name = sym(base) or "(heap) 0x%x" % base
            obj = env.node("obj:rwlock 0x%x" % base, "object", name, sub="pthread rwlock 0x%x" % base)
            env.node("thread:%d" % l, "thread", "LWP %d" % l, lwp=l, doing="pthread_rwlock(%s) in %s" % (name, caller))
            env.edge("thread:%d" % l, obj, "rwlock", "pthread rwlock %s" % name, None)
            if wr and wr in lwps:
                env.holds("thread:%d" % wr, obj, "write-locks %s" % name); owners[wr] = owners.get(wr, 0) + 1
            rows.append({"lwp": l, "kind": "rwlock", "lock": "0x%x" % base, "name": name, "owner": wr if wr in lwps else "",
                         "caller": caller, "state": "inferred" if base != ua else "read",
                         "why": "futex 0x%x; lock base from the symbol table or glibc layout; owner = __cur_writer (readers are not recorded)" % ua})
    env.section_table("Threads waiting for a pthread lock", [("lwp", "LWP"), ("kind", "Kind"), ("lock", "Lock"), ("name", "Name"),
                                                             ("owner", "Owner LWP"), ("caller", "Requested in"), ("state", "State"), ("why", "How")], rows)
    if owners:
        env.section_table("Owners", [("lwp", "Owner LWP"), ("waiters", "Waiters")],
                          [{"lwp": k, "waiters": v} for k, v in sorted(owners.items(), key=lambda kv: -kv[1])])
    env.fact("mutex_waits", len(rows))


run_reader("any.mutexes", main)
