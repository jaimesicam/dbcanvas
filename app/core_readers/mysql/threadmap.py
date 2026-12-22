# mysql.threadmap: session ↔ LWP ↔ pthread_t for every thread, quickly. current_thd is static
# TLS: its distance from the thread pointer is the same in every thread, so the slot is found by
# content (the 8-byte value equal to a THD known to Global_THD_manager) from each thread's pointer
# (x86-64 fs_base in NT_PRSTATUS, arm64 tpidr_el0 in NT_ARM_TLS). pthread_t = fs_base (x86-64) or
# tpidr_el0 − K (arm64, K found by content; 0x7c0 on glibc 2.34). Also labels the graph's mutex nodes
# (made by any.mutexes) for server mutexes: mysql_bin_log.LOCK_*, the query logs' LOCK_log.
# Lab: Percona Server 8.4.13 aarch64, 38 sessions mapped in ~10 ms (current_thd at tp + 0x18).
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x threadmap.py /usr/sbin/mysqld CORE
# @@LIB:mysql@@


def main(env):
    mach, thr = core_threads()
    with env.guard("sessions (Global_THD_manager)", "sessions"):
        sess = dict((r["thd"], r) for r in mysql_sessions())
    if not env.fields.get("sessions"):
        env.field("sessions", "read", "Global_THD_manager::thd_manager->thd_list")
    else:
        sess = {}
    tm = mysql_thread_map() if sess else dict(lwp_thd={}, offset=None, how="no sessions read", pmap={}, pmap_how="", gdb_tls_offset=None)
    if not sess:
        pm, K, phow = pthread_map(mach, thr); tm["pmap"] = pm; tm["pmap_how"] = phow
    lwp_thd = tm["lwp_thd"]
    env.field("current_thd", "read" if tm["offset"] is not None else "absent", tm["how"])
    env.field("pthread_t", "read" if tm["pmap"] else "absent", tm["pmap_how"])
    pt_of = dict((l, p) for p, l in tm["pmap"].items())
    rows = []; tmap = {}
    for l in core_info()["thread_order"]:
        a = lwp_thd.get(l); r = sess.get(a, {}) if a else {}
        rows.append({"lwp": l, "session": r.get("id", ""), "user": r.get("user", ""), "host": r.get("host", ""),
                     "command": r.get("command", ""), "state": r.get("state", ""), "query": (r.get("query") or "")[:200],
                     "thd": "0x%x" % a if a else "", "pthread": "0x%x" % pt_of[l] if l in pt_of else ""})
        sub = None
        if r.get("id") is not None:
            tmap[str(l)] = r["id"]
            sub = "session %d%s" % (r["id"], (" %s@%s" % (r.get("user", ""), r.get("host", ""))) if r.get("user") else "")
        env.node("thread:%d" % l, "thread", "LWP %d" % l, sub=sub, lwp=l, session=r.get("id"),
                 doing=("%s: %s" % (r.get("command", ""), r["query"][:120])) if r.get("query") else None)
    env.section_kv("Map", [("Threads", len(thr)), ("Sessions (Global_THD_manager)", len(sess)),
                           ("Threads with a session", len(tmap)),
                           ("current_thd slot", ("thread pointer %+d (0x%x)" % (tm["offset"], abs(tm["offset"]))) if tm["offset"] is not None else None,
                            "read" if tm["offset"] is not None else "absent", tm["how"]),
                           ("gdb's TLS offset of current_thd", ("0x%x" % tm["gdb_tls_offset"]) if tm.get("gdb_tls_offset") is not None else None,
                            "read" if tm.get("gdb_tls_offset") is not None else "absent", None if tm.get("gdb_tls_offset") is not None else "info address current_thd gave none"),
                           ("pthread_t", tm["pmap_how"] or None, "read" if tm["pmap"] else "absent")])
    env.section_table("Threads", [("lwp", "LWP"), ("session", "Session"), ("user", "User"), ("host", "Host"), ("command", "Command"),
                                  ("state", "State"), ("query", "Statement (masked)"), ("thd", "THD"), ("pthread", "pthread_t")], rows)
    env.fact("threadmap", {"lwp_session": tmap, "tls_offset": tm["offset"],
                           "pthread": dict(("0x%x" % p, l) for p, l in tm["pmap"].items())})
    env.fact("engine", "mysql")
    # name the server mutexes that threads wait on (node ids as any.mutexes makes them)
    with env.guard("mutex names"):
        names = mysql_mutex_names()
        if names:
            for l, t in thr.items():
                sc = syscall_state(mach, t["pc"]) and thread_syscall(t=t)
                if not sc or sc["kind"] != "futex" or sc["futex"]["uaddr"] is None: continue
                m = sc["futex"]["uaddr"]
                if m in names:
                    # label only: any.mutexes makes the waiter and holder edges for this node id
                    env.node("obj:mutex 0x%x" % m, "object", names[m], sub="pthread mutex 0x%x" % m)


run_reader("mysql.threadmap", main)
