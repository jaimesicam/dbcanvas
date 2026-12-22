# mysql.innodb: redo (current LSN from log_sys->sn, write_lsn, flushed_to_disk_lsn, checkpoint,
# checkpoint age against capacity, the current redo file), pending I/O (os_n_pending_*, reserved
# AIO slots with their file and since-when), buffer pool instances, page cleaner, history list
# length, purge state, the master thread's activity, server version.
# "Is the log writer stuck?" = write_lsn behind the current LSN; "redo full?" = age near capacity.
# Lab (Percona Server 8.4.13 aarch64): flushed and checkpoint LSNs equal SHOW ENGINE INNODB STATUS;
# pending writes 1 = Innodb_data_pending_writes. buf_pool_ptr and srv_conc were not readable there
# (the first is read here through its address; srv_conc is optimized out on that build).
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x innodb.py /usr/sbin/mysqld CORE
# @@LIB:mysql@@

LOG_BLOCK_SIZE = 512
LOG_BLOCK_HDR = 12
LOG_BLOCK_TRL = 4
LOG_BLOCK_DATA = LOG_BLOCK_SIZE - LOG_BLOCK_HDR - LOG_BLOCK_TRL   # 496


def sn_to_lsn(sn):
    """log_translate_sn_to_lsn (8.0.30+): data bytes → LSN including block headers/trailers"""
    return sn // LOG_BLOCK_DATA * LOG_BLOCK_SIZE + sn % LOG_BLOCK_DATA + LOG_BLOCK_HDR


def val(env, items, label, expr, conv=None, field=None):
    try:
        v, how = static_var(expr) if re.match(r"^[A-Za-z_:]+$", expr) else (ev(expr), "by name")
        x = conv(v) if conv else atomic_int(v)
        items.append((label, x))
        if field: env.field(field, "read", expr)
        return x
    except Exception as ex:
        items.append((label, None, "absent", "%s: %s" % (expr, dbc_errtext(ex))))
        if field: env.field(field, "absent", dbc_errtext(ex))
        return None


def list_len_walk(bp, name, limit=10000000):
    """length of an InnoDB UT_LIST by following its nodes (start, then <node>.next), or None"""
    try:
        lst = fld(bp, name)
        cur = fld(lst, "start", "first")
        node = None
        n = 0
        while int(cur) and n < limit:
            n += 1
            if node is None:
                for k in ("list", "m_list", name):
                    try:
                        fld(cur, k); node = k; break
                    except Exception:
                        pass
                if node is None: return None
            cur = fld(fld(cur, node), "next")
        return n
    except Exception:
        return None


def main(env):
    env.fact("engine", "mysql")
    srv = []
    ver = val(env, srv, "Server version", "server_version", lambda v: cstr(v, 100), "version")
    if ver: env.fact("version", ver)
    val(env, srv, "Master thread", "srv_main_thread_op_info", lambda v: cstr(int(v), 100))
    val(env, srv, "Shutdown state", "srv_shutdown_state", atomic_enum_text)
    val(env, srv, "Fatal semaphore wait threshold (s)", "srv_fatal_semaphore_wait_threshold")
    val(env, srv, "Buffer pool instances", "srv_buf_pool_instances")
    val(env, srv, "Page cleaners", "srv_n_page_cleaners")
    env.section_kv("Server", srv)
    # ---- redo
    redo = []; rf = {}
    with env.guard("log_sys", "redo"):
        lg = ev("log_sys").dereference()
        sn = fld_int(lg, "sn") & ((1 << 63) - 1)          # the top bit is the "locked" flag
        cur = sn_to_lsn(sn)
        wl = fld_int(lg, "write_lsn"); fl = fld_int(lg, "flushed_to_disk_lsn"); cp = fld_int(lg, "last_checkpoint_lsn")
        rf = {"current_lsn": cur, "write_lsn": wl, "flushed_lsn": fl, "checkpoint_lsn": cp,
              "not_written": cur - wl, "not_flushed": wl - fl, "checkpoint_age": cur - cp}
        redo += [("Current LSN (from log_sys->sn)", cur), ("write_lsn", "%d (%d bytes not written)" % (wl, cur - wl)),
                 ("flushed_to_disk_lsn", "%d (%d bytes written, not flushed)" % (fl, wl - fl)),
                 ("last_checkpoint_lsn", "%d (checkpoint age %d)" % (cp, cur - cp))]
        for f in ("buf_size", "n_log_ios"):
            x = fld_int(lg, f, default=None)
            if x is not None: redo.append(("log_sys->" + f, x))
        try:
            capv = fld(fld(lg, "m_capacity"), "m_exposed")
            for f in ("m_soft_logical_capacity", "m_hard_logical_capacity"):
                x = fld_int(capv, f, default=None)
                if x is not None: redo.append((f.replace("m_", "", 1), x)); rf[f[2:]] = x
            if rf.get("soft_logical_capacity"):
                redo.append(("Checkpoint age / soft capacity", "%.1f %%" % (100.0 * rf["checkpoint_age"] / rf["soft_logical_capacity"])))
        except Exception as ex:
            redo.append(("Redo capacity", None, "absent", dbc_errtext(ex)))
        try:
            h = fld(lg, "m_current_file_handle")
            p = stdstr(fld(h, "m_file_path")); fd = int(fld(h, "m_raw_handle")["m_file"])
            redo.append(("Current redo file", "%s (fd %d)" % (p, fd))); rf["file"] = p; rf["fd"] = fd
        except Exception as ex:
            redo.append(("Current redo file", None, "absent", dbc_errtext(ex)))
        env.field("redo", "read", "log_sys")
    val(env, redo, "innodb_redo_log_capacity", "srv_redo_log_capacity")
    env.section_kv("Redo log", redo)
    if rf: env.fact("redo", rf)
    # ---- pending I/O
    io = []; pend = {}
    for n in ("os_n_pending_reads", "os_n_pending_writes", "fil_n_pending_tablespace_flushes", "os_n_fsyncs", "os_n_file_reads", "os_n_file_writes"):
        x = val(env, io, n, n)
        if x is not None: pend[n] = x
    slots = []
    for an in ("AIO::s_reads", "AIO::s_writes", "AIO::s_ibuf", "AIO::s_log", "AIO::s_sync"):
        try:
            a = ev(an)
            if int(a) == 0: continue
            a = a.dereference(); p, k, ST = stdvec(a["m_slots"]); nres = 0
            for j in range(k):
                s = gdb.Value(p + j * ST.sizeof).cast(ST.pointer())
                if not fld_int(s, "is_reserved", default=0): continue
                nres += 1
                if len(slots) < 200:
                    rt = None
                    try: rt = chrono_seconds(fld(s, "reservation_time"))
                    except Exception: pass
                    slots.append({"array": an, "slot": fld_int(s, "pos", default=j), "file": cstr(int(fld(s, "name")), 400),
                                  "offset": fld_int(s, "offset", default=""), "len": fld_int(s, "len", default=""),
                                  "type": fld_int(fld(s, "type"), "m_type", default=""), "done": fld_int(s, "io_already_done", default=""),
                                  "since_steady": "%.3f" % rt if rt is not None else ""})
            io.append(("%s reserved slots" % an, "%d of %d" % (nres, k)))
        except Exception as ex:
            if "no field" in str(ex).lower() or "no symbol" in str(ex).lower(): continue
            io.append(("%s" % an, None, "absent", dbc_errtext(ex)))
    env.section_kv("Pending I/O", io)
    if slots:
        env.section_table("Reserved AIO slots", [("array", "Array"), ("slot", "Slot"), ("file", "File"), ("offset", "Offset"), ("len", "Length"),
                                                 ("type", "Type"), ("done", "Done"), ("since_steady", "Reserved at (steady s)")], slots)
    pend["aio_reserved"] = len(slots)
    env.fact("pending_io", pend)
    # ---- buffer pool (addresses, so buf_pool_ptr as an array pointer works with or without its bounds)
    bprows = []
    with env.guard("buffer pool", "buffer_pool"):
        n = int(ev("srv_buf_pool_instances"))
        bpv, how = static_var("buf_pool_ptr")
        BP = gdb.lookup_type("buf_pool_t")
        base = int(bpv) if bpv.type.strip_typedefs().code == gdb.TYPE_CODE_PTR else int(bpv.address)
        for i in range(n):
            bp = gdb.Value(base + i * BP.sizeof).cast(BP.pointer())
            bprows.append({"instance": i, "size": fld_int(bp, "curr_size", default=""),
                           "free": fld_int(fld(bp, "free"), "count", default=""), "lru": fld_int(fld(bp, "LRU"), "count", default=""),
                           "dirty": fld_int(fld(bp, "flush_list"), "count", default=""),
                           "pend_reads": fld_int(bp, "n_pend_reads", default="")})
        for r in bprows:
            # B7: a dirty count equal to the LRU length is a mis-read (truth 3940 against 8191):
            # walk the flush list instead of trusting it
            if r["dirty"] != "" and r["dirty"] == r["lru"] and r["lru"]:
                n = list_len_walk(gdb.Value(base + r["instance"] * BP.sizeof).cast(BP.pointer()), "flush_list")
                r["dirty"] = n if n is not None else "? (read equal to the LRU length: not trusted)"
        env.section_table("Buffer pool instances (pages)", [("instance", "#"), ("size", "Size"), ("free", "Free"), ("lru", "LRU"),
                                                            ("dirty", "Dirty (flush list)"), ("pend_reads", "Pending reads")], bprows)
        env.field("buffer_pool", "read", how)
    # ---- page cleaner, purge, history
    tx = []
    with env.guard("page cleaner"):
        pcv, how = static_var("page_cleaner")
        t = pcv.type.strip_typedefs()
        if t.code == gdb.TYPE_CODE_PTR: pc = pcv
        elif "unique_ptr" in str(t): pc = gdb.Value(u64(int(pcv.address))).cast(gdb.lookup_type("page_cleaner_t").pointer())
        else: pc = pcv.address
        tx.append(("Page cleaner", "requested %s, slots %s, requested %s, flushing %s, finished %s, running %s (%s)" % tuple(
            [fld_int(pc, f, default="?") for f in ("requested", "n_slots", "n_slots_requested", "n_slots_flushing", "n_slots_finished", "is_running")] + [how])))
    hl = val(env, tx, "History list length", "trx_sys->rseg_history_len", None, "history_list")
    if hl is not None: env.fact("history_list", hl)
    val(env, tx, "Purge state", "purge_sys->state", atomic_enum_text)
    val(env, tx, "Purge running", "purge_sys->running")
    val(env, tx, "innodb_thread_concurrency", "srv_thread_concurrency")
    # srv_conc is a file static: by name it can be optimized out (B7: a TypeError); through its
    # address (static_var) and the fields by offset
    try:
        sc, how = static_var("srv_conc")
        tx.append(("Threads inside InnoDB (srv_conc.n_active)", fld_int(sc, "n_active")))
        tx.append(("Threads queued (srv_conc.n_waiting)", fld_int(sc, "n_waiting")))
    except Exception as ex:
        tx.append(("Threads inside InnoDB (srv_conc)", None, "absent", "srv_conc: %s" % dbc_errtext(ex)))
    env.section_kv("Transactions, purge, concurrency", tx)
    if not rf and not [k for k in pend if k != "aio_reserved"] and not bprows:
        env.ok = False; env.error("no InnoDB state could be read (needs debuginfo for this build)")


run_reader("mysql.innodb", main)
