# mysql.files: fd → file for InnoDB tablespaces (fil_system shards → fil_space_t → fil_node_t),
# the current redo file (log_sys->m_current_file_handle), the binary log and its index, the slow
# and general query logs, doublewrite files, mysys my_file_info (stride calibrated on the binlog
# index) and client sockets; then every thread blocked in a file system call gets its file and a
# "disk" edge to obj:fd N (the same node any.syscalls makes, named here). On arm64 crash cores,
# where the fd is lost from x0, the fd is recovered from the frame that made the call (log writer
# → redo file, tablespace extension → the fil_node being extended, slow-log writer → slow log):
# marked inferred with the rule.
# Lab: Percona Server 8.4.13 aarch64: all 29 InnoDB files, redo, binlog, slow log and sockets
# matched /proc/PID/fd. Not covered: deleted temporary files, the error log (fds 1, 2).
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x files.py /usr/sbin/mysqld CORE
# @@LIB:mysql@@


def main(env):
    mach, thr = core_threads()
    fdm = mysql_fdmap()
    for n in fdm["notes"]: env.note(n)
    fds = fdm["fds"]; paths = fdm["paths"]
    if not fds:
        env.ok = False; env.error("no fd could be named from the server's structures (needs debuginfo): " + "; ".join(fdm["notes"][:4]))
    env.field("fil_system", "read" if fdm["fil_nodes"] else "absent", next((n for n in fdm["notes"] if n.startswith("fil_system")), ""))
    env.field("redo", "read" if fdm["redo"] else "absent", next((n for n in fdm["notes"] if n.startswith("redo")), "log_sys->m_current_file_handle"))
    rows = []
    for fd in sorted(fds):
        for w in fds[fd]: rows.append({"fd": fd, "what": w})
    env.section_table("fd → file (server structures)", [("fd", "fd"), ("what", "What the server's structures say")], rows)
    try:
        lim = int(ev("open_files_limit"))
        env.section_kv("Open files", [("Named fds", len(fds)), ("open_files_limit", lim),
                                      ("InnoDB files open", sum(1 for n in fdm["fil_nodes"] if n.get("open"))),
                                      ("InnoDB files known", len(fdm["fil_nodes"]))])
    except Exception:
        env.section_kv("Open files", [("Named fds", len(fds)), ("InnoDB files open", sum(1 for n in fdm["fil_nodes"] if n.get("open")))])
    busy = [n for n in fdm["fil_nodes"] if (n.get("pending_ios") or n.get("pending_flushes") or n.get("being_extended"))]
    if busy:
        env.section_table("InnoDB files with I/O in flight", [("space", "Space"), ("name", "File"), ("fd", "fd"), ("pending_ios", "Pending I/O"),
                                                              ("pending_flushes", "Pending flushes"), ("being_extended", "Being extended")], busy)
    # ---- threads in file system calls
    stacks = None
    try:
        stacks, how = all_stacks()
    except Exception as ex:
        env.note("stacks unavailable (%s): arm64 fd recovery by frame is off" % dbc_errtext(ex))
    trows = []
    for l in core_info()["thread_order"]:
        t = thr[l]
        st = syscall_state(mach, t["pc"])
        if not st: continue
        sc = decode_syscall(mach, t, st)
        if sc["name"] not in FD_ARG0 or sc["kind"] not in ("disk", "rw"): continue
        fd = sc.get("fd"); state = "read"; rule = "fd from the registers"
        if fd is None:
            names = frame_names(stacks.get(l, [])) if stacks else []
            fd, p, rule = recover_fd_by_frame(names, sc, fdm)
            state = "inferred" if fd is not None else "absent"
        if fd is None:
            trows.append({"lwp": l, "call": sc["name"], "args": sc["args_text"], "fd": "?", "file": "", "state": state, "how": rule}); continue
        what = paths.get(fd)
        if what is None and fd not in fds:
            trows.append({"lwp": l, "call": sc["name"], "args": sc["args_text"], "fd": fd, "file": "(not in the server's structures)", "state": state, "how": rule})
            continue
        what = what or fds[fd][0]
        if what.startswith("socket:"):  # a client socket read/write: not a disk wait
            trows.append({"lwp": l, "call": sc["name"], "args": sc["args_text"], "fd": fd, "file": what, "state": state, "how": rule}); continue
        trows.append({"lwp": l, "call": sc["name"], "args": sc["args_text"], "fd": fd, "file": what, "state": state, "how": rule})
        obj = env.node("obj:fd %d" % fd, "file", what, sub="fd %d" % fd)
        env.node("thread:%d" % l, "thread", "LWP %d" % l, lwp=l, doing="%s(fd %d = %s)" % (sc["name"], fd, what))
        env.edge("thread:%d" % l, obj, "disk", "%s(%s) on %s" % (sc["name"], sc["args_text"], what), None,
                 inferred=rule if state == "inferred" else None)
    env.section_table("Threads in file system calls", [("lwp", "LWP"), ("call", "Call"), ("args", "Arguments"), ("fd", "fd"),
                                                       ("file", "File"), ("state", "State"), ("how", "How")], trows)
    env.fact("files", {"named_fds": len(fds), "redo": fdm["redo"], "threads_in_file_io": len([r for r in trows if r["fd"] != "?"])})


run_reader("mysql.files", main)
