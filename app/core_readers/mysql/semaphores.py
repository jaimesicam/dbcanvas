# mysql.innodb.semaphores: the SEMAPHORES section of SHOW ENGINE INNODB STATUS rebuilt from the
# InnoDB sync array, on a server too hung to print it: every reserved cell (the waiting thread,
# file:line of the request, latch type), the latch (rw_lock_t: lock_word, writer_thread, created
# at; ib mutex: id, lock word, m_owner = "locked by"), the holder as an LWP (pthread_t → LWP map),
# and how long each has waited (reservation_time is steady_clock: an interval between the newest
# steady stamp and the earliest monotonic deadline of a sleeping thread). Contributes "latch"
# edges waiter → obj:latch … and "holds" edges holder → obj:latch ….
# Lab (Percona Server 8.4.13 aarch64): reservation counts equal the live ones; on the crash core
# the three waiters on TEMP_POOL_MANAGER and "locked by" equal what the error log printed.
# rw-latch holders: written, no such wait occurred in the lab. Page latches and block mutexes live
# in the buffer pool, which is not in a core by default: their state cannot be read.
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x semaphores.py /usr/sbin/mysqld CORE
# @@LIB:mysql@@


def main(env):
    mach, thr = core_threads()
    pmap, K, phow = pthread_map(mach, thr)
    env.field("pthread_t", "read" if pmap else "absent", phow)
    cells, totals = sync_cells(pmap)
    env.field("sync_wait_array", "read", "%d array(s)" % len(totals))
    mono, real = deadlines(mach, thr)
    steady_lower = max([c["since"] for c in cells if c.get("since")] + [0]) or None
    steady_upper = mono[0][0] if mono else None
    thr_s = None
    try:
        thr_s = int(ev("srv_fatal_semaphore_wait_threshold"))
    except Exception as ex:
        env.field("srv_fatal_semaphore_wait_threshold", "absent", dbc_errtext(ex))
    res = sum(t["res_count"] for t in totals); nres = sum(t["n_reserved"] for t in totals)
    env.section_kv("OS WAIT ARRAY INFO", [("Reservation count", res), ("Cells reserved now", nres),
                                          ("Arrays", len(totals)),
                                          ("Fatal semaphore wait threshold", "%d s" % thr_s if thr_s is not None else None,
                                           "read" if thr_s is not None else "absent"),
                                          ("Steady clock now", "[%s, %s]" % ("%.3f" % steady_lower if steady_lower else "?", "%.3f" % steady_upper if steady_upper else "?"),
                                           "inferred", "lower: newest reservation_time; upper: earliest pending CLOCK_MONOTONIC deadline")])
    rows = []; waits = []; lines = []
    for c in sorted(cells, key=lambda c: c.get("since") or 0):
        li = latch_info(c, pmap)
        wmin = (steady_lower - c["since"]) if (steady_lower and c.get("since")) else None
        wmax = (steady_upper - c["since"]) if (steady_upper and c.get("since")) else None
        rows.append({"lwp": c["lwp"] or "", "pthread": "0x%x" % c["pthread"], "at": "%s:%d" % (c["file"], c["line"]),
                     "type": c["type_name"], "latch": li["name"], "state": li["state"], "holder": li["holder"] or "",
                     "waited": ("%.1f–%.1f s" % (wmin, wmax)) if (wmin is not None and wmax is not None) else ("≥ %.1f s" % wmin if wmin is not None else "?"),
                     "detail": li["text"]})
        lines.append("--Thread 0x%x (LWP %s) has waited at %s line %d for %s the semaphore:\n%s, %s" % (
            c["pthread"], c["lwp"] or "?", c["file"], c["line"], rows[-1]["waited"], c["type_name"], li["text"]))
        waits.append({"lwp": c["lwp"], "at": rows[-1]["at"], "latch": li["name"], "holder": li["holder"], "wait_min_s": wmin, "wait_max_s": wmax})
        obj = env.node("obj:latch %s 0x%x" % (li["name"], c["latch"]), "object", li["name"], sub="InnoDB %s at 0x%x" % (c["type_name"].lower(), c["latch"]))
        if c["lwp"]:
            env.node("thread:%d" % c["lwp"], "thread", "LWP %d" % c["lwp"], lwp=c["lwp"], doing="waits for %s at %s:%d" % (li["name"], c["file"], c["line"]))
            env.edge("thread:%d" % c["lwp"], obj, "latch", "%s %s requested at %s:%d" % (c["type_name"], li["name"], c["file"], c["line"]),
                     round(wmin, 1) if wmin is not None else None, since_s_max=round(wmax, 1) if wmax is not None else None)
        else:
            env.note("cell %d: thread 0x%x is not a thread of this core (pthread_t map: %s)" % (c["cell"], c["pthread"], phow))
        if li["holder"] and c["lwp"]:   # a holds edge only beside a waiter's edge (contract)
            env.node("thread:%d" % li["holder"], "thread", "LWP %d" % li["holder"], lwp=li["holder"])
            env.holds("thread:%d" % li["holder"], obj, "holds %s (%s)" % (li["name"], li["state"]))
    env.section_table("Threads waiting for an InnoDB latch", [("lwp", "LWP"), ("pthread", "Thread"), ("at", "Requested at"), ("type", "Type"),
                                                              ("latch", "Latch"), ("state", "Latch state"), ("holder", "Holder LWP"),
                                                              ("waited", "Waited"), ("detail", "Detail")], rows)
    env.text("SEMAPHORES (rebuilt from the core)",
             "OS WAIT ARRAY INFO: reservation count %d\n" % res + ("\n".join(lines) if lines else "no thread waits for an InnoDB latch"))
    env.fact("semaphores", {"reservation_count": res, "reserved": nres, "threshold_s": thr_s, "waits": waits,
                            "steady_now": [steady_lower, steady_upper]})


run_reader("mysql.innodb.semaphores", main)
