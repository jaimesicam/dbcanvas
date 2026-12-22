# _lib/mysql.py: MySQL / Percona Server structures several readers share (needs debuginfo):
# sessions from Global_THD_manager, the LWP ↔ THD map (current_thd by thread pointer), the fd map
# from InnoDB and server structures, the InnoDB sync array and latch holders, mutex names.
# Ported from coredump-lab-2026-12-19/mysql-hang/scripts (run on Percona Server 8.4.13 aarch64).
# requires: base, elfcore, syscalls, tls, stacks, mask
import re, struct


# ------------------------------------------------------------------------------ small containers
def stdvec(v):
    """std::vector<T> → (start address, count, element type)"""
    im = v["_M_impl"]; s = im["_M_start"]; e = im["_M_finish"]
    et = s.type.strip_typedefs().target()
    return int(s), ((int(e) - int(s)) // et.sizeof if et.sizeof else 0), et


def umap_nodes(m, limit=1000000):
    """libstdc++ unordered_map node addresses (value at node + 8)"""
    n = int(m["_M_h"]["_M_before_begin"]["_M_nxt"]); i = 0
    while n and i < limit:
        yield n
        n = u64(n); i += 1


def lex_str(v, max=4096):
    """LEX_CSTRING / LEX_STRING / Name_string {str, length}"""
    for p, l in (("str", "length"), ("m_ptr", "m_length")):
        try:
            n = int(v[l]); a = int(v[p])
            return rd(a, min(n, max)).decode("utf-8", "replace") if (n and a) else ""
        except Exception:
            continue
    return cstr(v, max)


# ------------------------------------------------------------------------------ sessions
def mysql_thds():
    """[THD address] from Global_THD_manager::thd_manager->thd_list[0..7] (Prealloced_array)"""
    c = dbc_cache()
    if "mysql_thds" in c: return c["mysql_thds"]
    mgr = ev("Global_THD_manager::thd_manager")
    out = []
    for p in range(8):
        try:
            arr = mgr["thd_list"][p]
        except Exception:
            break
        isz = int(arr["m_inline_size"])
        if isz >= 0:
            n = isz; base = int(arr["m_buff"].address)
        else:
            n = int(arr["m_ext"]["m_alloced_size"]); base = int(arr["m_ext"]["m_array_ptr"])
        for i in range(min(n, 100000)):
            a = u64(base + 8 * i)
            if a: out.append(a)
    c["mysql_thds"] = out
    return out


def thd_ptr(addr):
    return gdb.Value(addr).cast(gdb.lookup_type("THD").pointer())


def mysql_sessions():
    """[dict(thd, id, command, query (masked), start, state, user, host, fd, peer)]"""
    c = dbc_cache()
    if "mysql_sessions" in c: return c["mysql_sessions"]
    rows = []
    for a in mysql_thds():
        thd = thd_ptr(a); r = {"thd": a}
        try:
            r["id"] = int(fld(thd, "m_thread_id", "thread_id"))
        except Exception:
            continue
        try: r["command"] = str(fld(thd, "m_command", "command")).replace("COM_", "")
        except Exception: pass
        try:
            q = fld(thd, "m_query_string", "query_string")
            r["query"] = mask_sql(lex_str(q, 400))
        except Exception:
            r["query"] = ""
        try: r["start"] = timespec_seconds(fld(thd, "start_time"))
        except Exception: pass
        try:
            pi = int(fld(thd, "m_proc_info", "proc_info")); r["state"] = cstr(pi, 100) if pi else ""
        except Exception: pass
        try:
            sec = fld(thd, "m_security_ctx", "security_ctx")
            if int(sec):
                r["user"] = lex_str(fld(sec, "m_user", "user"), 200)
                try: r["host"] = lex_str(fld(sec, "m_host_or_ip", "m_host", "host_or_ip"), 200)
                except Exception: pass
        except Exception: pass
        try:
            vio = fld(fld(thd, "net"), "vio")
            if int(vio):
                vv = vio.dereference()
                r["fd"] = int(vv["mysql_socket"]["fd"])
                ra = int(vv["remote"].address); fam = struct.unpack("<H", rd(ra, 2))[0]
                if fam == 2:
                    r["peer"] = "%d.%d.%d.%d:%d" % (tuple(rd(ra + 4, 4)) + (struct.unpack(">H", rd(ra + 2, 2))[0],))
                elif fam == 10:
                    b = rd(ra + 8, 16); r["peer"] = "[%s]:%d" % (":".join("%x" % x for x in struct.unpack(">8H", b)), struct.unpack(">H", rd(ra + 2, 2))[0])
                elif fam == 1: r["peer"] = "unix socket"
                elif fam == 0: r["peer"] = "local"
        except Exception: pass
        rows.append(r)
    c["mysql_sessions"] = rows
    return rows


def mysql_thread_map():
    """dict(lwp_thd {lwp: THD address}, offset, how, pmap {pthread_t: lwp}, pmap_how): current_thd of
    every thread found by content (the thread-local slot, same distance from the thread pointer in
    every thread, holding a THD known to Global_THD_manager). Measured: arm64 tp + 0x18, 38
    sessions in ~10 ms. Threads with no THD in that slot are idle or background threads."""
    c = dbc_cache()
    if "mysql_thread_map" in c: return c["mysql_thread_map"]
    mach, thr = core_threads()
    thds = set(mysql_thds())
    hits, off, n = tls_slot_scan(mach, thr, thds)
    how = "current_thd found by content at thread pointer %s0x%x in %d threads" % ("-" if (off or 0) < 0 else "+", abs(off or 0), n) if off is not None else "no thread-local slot holds a known THD"
    if off is not None:
        # every thread: read the slot (a THD not in the list, e.g. being destroyed, is still shown)
        allv = tls_slot_read(mach, thr, off)
        for l, v in allv.items():
            if v and v not in hits and v in thds: hits[l] = v
    pmap, K, phow = pthread_map(mach, thr)
    res = dict(lwp_thd=hits, offset=off, how=how, pmap=pmap, pmap_how=phow, gdb_tls_offset=tls_offset_from_gdb("current_thd"))
    c["mysql_thread_map"] = res
    return res


# ------------------------------------------------------------------------------ fd → file
def mysql_fdmap():
    """({fd: [description, …]}, {fd: path}, notes) from InnoDB fil_system nodes, the current redo file,
    the binary log and its index, the slow/general query log, mysys my_file_info and client sockets."""
    c = dbc_cache()
    if "mysql_fdmap" in c: return c["mysql_fdmap"]
    m = {}; paths = {}; notes = []; nodes = []

    def put(fd, what, path=None):
        if fd is not None and fd >= 0:
            m.setdefault(fd, []).append(what)
            if path and fd not in paths: paths[fd] = path

    try:
        fs, how = static_var("fil_system")
        if fs.type.strip_typedefs().code == gdb.TYPE_CODE_PTR: fs = fs.dereference()
        NODE = gdb.lookup_type("fil_node_t"); SPACE = gdb.lookup_type("fil_space_t").pointer()
        SHARD = gdb.lookup_type("Fil_shard").pointer()
        a, cnt, _ = stdvec(fs["m_shards"]); nsp = 0
        for i in range(cnt):
            shard = gdb.Value(u64(a + 8 * i)).cast(SHARD).dereference()
            for n in umap_nodes(shard["m_spaces"]):
                sp = gdb.Value(u64(n + 16)).cast(SPACE).dereference(); nsp += 1
                p, k, _ = stdvec(sp["files"])
                for j in range(k):
                    nd = gdb.Value(p + j * NODE.sizeof).cast(NODE.pointer())
                    try:
                        name = cstr(int(fld(nd, "name")), 1024)
                        isopen = bool(int(fld(nd, "is_open")))
                        row = dict(space=int(sp["id"]), name=name, open=isopen,
                                   fd=int(fld(fld(nd, "handle"), "m_file")) if isopen else None,
                                   pages=fld_int(nd, "size", default=None),
                                   pending_ios=fld_int(nd, "n_pending_ios", default=None),
                                   pending_flushes=fld_int(nd, "n_pending_flushes", default=None),
                                   being_extended=fld_int(nd, "is_being_extended", default=None))
                        nodes.append(row)
                        if isopen:
                            put(row["fd"], "InnoDB space %d file %s (pending_ios %s, pending_flushes %s, being_extended %s)" % (
                                row["space"], name, row["pending_ios"], row["pending_flushes"], row["being_extended"]), name)
                    except Exception as ex:
                        notes.append("fil_node: %s" % dbc_errtext(ex))
        notes.append("fil_system (%s): %d spaces, %d files" % (how, nsp, len(nodes)))
    except Exception as ex:
        notes.append("fil_system: %s" % dbc_errtext(ex))
    redo = None
    try:
        lg = ev("log_sys").dereference(); h = lg["m_current_file_handle"]
        fd = int(fld(h, "m_raw_handle")["m_file"]); path = stdstr(fld(h, "m_file_path"))
        redo = dict(fd=fd, path=path, file_id=fld_int(h, "m_file_id", default=None))
        put(fd, "InnoDB redo, current file %s (log_sys->m_current_file_handle)" % path, path)
    except Exception as ex:
        notes.append("redo file handle: %s" % dbc_errtext(ex))
    try:
        bl = ev("mysql_bin_log")
        name = cstr(int(bl["log_file_name"].address), 512)
        try:
            bf = bl["m_binlog_file"].dereference()
            head = u64(int(bf["m_pipeline_head"].address))
            ioc = gdb.Value(head).cast(gdb.lookup_type("IO_CACHE_ostream").pointer()).dereference()["m_io_cache"]
            put(int(ioc["file"]), "binary log %s (mysql_bin_log.m_binlog_file IO_CACHE)" % name, name)
        except Exception as ex:
            notes.append("binlog file: %s" % dbc_errtext(ex))
        iname = cstr(int(bl["index_file_name"].address), 512)
        put(int(bl["index_file"]["file"]), "binary log index %s" % iname, iname)
    except Exception as ex:
        notes.append("binlog: %s" % dbc_errtext(ex))
    qlogs = {}
    try:
        fh = ev("query_logger")["file_log_handler"]
        if int(fh):
            for lg in ("mysql_slow_log", "mysql_log"):
                fl = fh.dereference()[lg]
                nm = cstr(int(fl["log_file_name"].address), 512)
                try:
                    fd = int(fl["log_file"]["file"])
                    if fd >= 0:
                        put(fd, "%s %s (query_logger)" % ("slow query log" if lg == "mysql_slow_log" else "general log", nm), nm)
                        qlogs[lg] = fd
                except Exception as ex:
                    notes.append("%s: %s" % (lg, dbc_errtext(ex)))
    except Exception as ex:
        notes.append("query logs: %s" % dbc_errtext(ex))
    try:
        files, how = static_var("dblwr::Double_write::s_files")
        p, k, et = stdvec(files)
        for j in range(k):
            f = gdb.Value(p + j * et.sizeof).cast(et.pointer())
            fd = int(fld(fld(f, "m_pfs"), "m_file")); nm = stdstr(fld(f, "m_name"))
            put(fd, "InnoDB doublewrite file %s" % nm, nm)
        notes.append("doublewrite files: %d (%s; not verified on a lab core)" % (k, how))
    except Exception as ex:
        notes.append("doublewrite files: %s" % dbc_errtext(ex))
    try:
        v = None
        for nm in ("'(anonymous namespace)::fivp'", "fivp", "'my_file.cc'::fivp"):
            try:
                v = ev(nm); break
            except gdb.error:
                pass
        if v is None: raise gdb.error("no fivp symbol")
        im = v.dereference()["_M_impl"]; a = int(im["_M_start"]); b = int(im["_M_finish"])
        # vector<FileInfo>, index = fd. gdb's element size did not match the core on 8.4.13 (16 bytes
        # measured, gdb said 8), so the stride is calibrated on the binlog index, whose fd and name are known.
        esz = im["_M_start"].type.target().sizeof; names = {}; i = 0
        while a + i * 8 < b and i < 65536:
            nm = u64(a + i * 8)
            if nm and (nm >> 47) == 0 and nm > 0x10000:
                s = cstr(nm, 300)
                if s and s != "?" and s.isprintable(): names[i * 8] = s
            i += 1
        step = esz
        try:
            ifd = int(ev("mysql_bin_log")["index_file"]["file"]); iname = cstr(int(ev("mysql_bin_log")["index_file_name"].address))
            hit = [off for off, s in names.items() if s == iname or s.endswith(iname.lstrip("."))]
            if hit and ifd > 0: step = min(hit) // ifd
        except Exception as ex:
            notes.append("my_file_info calibration: %s" % dbc_errtext(ex))
        notes.append("my_file_info: element stride %d bytes (gdb sizeof %d)" % (step, esz))
        for off, s in sorted(names.items()):
            if step and off % step == 0: put(off // step, "mysys my_file_info: %s" % s, s)
    except Exception as ex:
        notes.append("my_file_info: %s" % dbc_errtext(ex))
    try:
        for r in mysql_sessions():
            if r.get("fd") is not None:
                put(r["fd"], "client socket of session %d (%s, %s)" % (r["id"], r.get("peer", "?"), r.get("command", "")),
                    "socket: session %d %s" % (r["id"], r.get("peer", "")))
    except Exception as ex:
        notes.append("client sockets: %s" % dbc_errtext(ex))
    res = dict(fds=m, paths=paths, notes=notes, fil_nodes=nodes, redo=redo, qlogs=qlogs)
    c["mysql_fdmap"] = res
    return res


def recover_fd_by_frame(names, sc, fdm):
    """arm64 crash cores lose x0 (the fd) of a blocked call; recover it from the frame that made the
    call. Returns (fd, path, rule) or (None, None, why)."""
    nm = sc["name"]
    redo = fdm.get("redo")
    if nm in ("pwrite64", "pwritev", "fsync", "fdatasync") and has_frame(names, r"Log_file_handle::|log_writer|log_flusher|log_files_write|log_write_buffer"):
        if redo: return redo["fd"], redo["path"], "the log writer/flusher frame writes the current redo file (log_sys->m_current_file_handle)"
    if nm in ("fallocate", "pwrite64", "ftruncate") and has_frame(names, r"fsp_try_extend|fil_space_extend|os_file_set_size|fil_tablespace_extend|Fil_shard::space_extend"):
        ext = [n for n in fdm.get("fil_nodes", []) if n.get("being_extended") and n.get("fd") is not None]
        if len(ext) == 1: return ext[0]["fd"], ext[0]["name"], "the one fil_node with is_being_extended=1"
        if ext: return None, None, "%d files are being extended (%s): not decidable from frames" % (len(ext), ", ".join(n["name"] for n in ext[:4]))
    if nm in ("write", "writev", "pwrite64") and has_frame(names, r"File_query_log::write_slow|Query_logger::slow_log_write"):
        fd = fdm.get("qlogs", {}).get("mysql_slow_log")
        if fd is not None: return fd, fdm["paths"].get(fd), "the slow-log writer frame (File_query_log::write_slow) writes the slow log"
    if nm in ("write", "writev", "pwrite64") and has_frame(names, r"File_query_log::write_general|Query_logger::general_log"):
        fd = fdm.get("qlogs", {}).get("mysql_log")
        if fd is not None: return fd, fdm["paths"].get(fd), "the general-log writer frame writes the general log"
    return None, None, "no frame rule names this call's file"


# ------------------------------------------------------------------------------ InnoDB sync array and latches
SYNC_TYPE_LABELS = (("RW_LOCK_S", "S-lock on RW-latch"), ("RW_LOCK_X", "X-lock on RW-latch"),
                    ("RW_LOCK_SX", "SX-lock on RW-latch"), ("RW_LOCK_X_WAIT", "X-lock (wait_ex) on RW-latch"),
                    ("SYNC_MUTEX", "Mutex"), ("SYNC_BUF_BLOCK", "Block mutex"))


def sync_cells(pmap):
    """reserved cells of every InnoDB sync array: [dict(array, cell, addr, latch, type, type_name, file,
    line, pthread, lwp, waiting, since (steady seconds), n_reserved, res_count)], and per-array totals"""
    out = []; totals = []
    arrp = ev("sync_wait_array"); n = int(ev("sync_array_size"))
    CT = gdb.lookup_type("sync_cell_t"); o = {}
    for f in ("latch", "request_type", "file", "line", "thread_id", "waiting", "signal_count", "reservation_time"):
        r = field_path(CT, f)
        if r is not None: o[f] = r[0]
    tn = {}
    for nm, label in SYNC_TYPE_LABELS:
        try: tn[int(ev("(int)" + nm))] = label
        except gdb.error: pass
    for i in range(n):
        arr = arrp[i].dereference(); nc = int(arr["n_cells"]); base = int(arr["cells"])
        totals.append(dict(array=i, n_cells=nc, n_reserved=int(arr["n_reserved"]), res_count=int(arr["res_count"])))
        blob = rd(base, nc * CT.sizeof)
        for cidx in range(nc):
            b = cidx * CT.sizeof
            latch = struct.unpack_from("<Q", blob, b + o["latch"])[0]
            if not latch: continue
            pt = struct.unpack_from("<Q", blob, b + o["thread_id"])[0]
            rt = struct.unpack_from("<q", blob, b + o["reservation_time"])[0] if "reservation_time" in o else None
            ty = struct.unpack_from("<Q", blob, b + o["request_type"])[0]
            out.append(dict(array=i, cell=cidx, addr=base + b, latch=latch, type=ty, type_name=tn.get(ty, "type %d" % ty),
                            file=cstr(struct.unpack_from("<Q", blob, b + o["file"])[0], 200).split("/")[-1],
                            line=struct.unpack_from("<Q", blob, b + o["line"])[0], pthread=pt, lwp=pmap.get(pt),
                            waiting=blob[b + o["waiting"]] if "waiting" in o else None,
                            since=(rt / 1e9) if rt is not None else None))
    return out, totals


XD = 0x20000000
XH = 0x10000000


def rw_state(lw):
    """rw_lock_t::lock_word → text (X_LOCK_DECR 0x20000000, X_LOCK_HALF_DECR 0x10000000)"""
    if lw == XD: return "not locked"
    if lw > XH: return "S-locked by %d reader(s)" % (XD - lw)
    if lw == XH: return "SX-locked"
    if lw > 0: return "SX-locked and %d reader(s)" % (XH - lw)
    if lw == 0: return "X-locked"
    if lw > -XH: return "X-lock reserved (wait_ex): its writer waits for %d reader(s) to leave" % (-lw)
    if lw == -XH: return "X- and SX-locked"
    return "X-locked recursively (lock_word %d)" % lw


def rw_has_writer(lw):
    return lw <= 0 or (0 < lw <= XH)


def latch_info(c, pmap):
    """dict(name, text, holder (lwp or None), holder_pthread, state) for a sync cell's latch"""
    r = {"holder": None, "holder_pthread": None, "text": "", "name": "?", "state": ""}
    try:
        rd(c["latch"], 8)
    except Exception:
        r["text"] = ("latch at 0x%x: its memory is not in the core (a page latch or block mutex inside a buf_block_t, "
                     "left out with the buffer pool: innodb_buffer_pool_in_core_file=OFF): state and holder cannot be read" % c["latch"])
        r["name"] = "page latch / block mutex (buffer pool, not dumped)"
        return r
    if "RW" in c["type_name"]:
        v = gdb.Value(c["latch"]).cast(gdb.lookup_type("rw_lock_t").pointer())
        lw = s32(atomic_int(fld(v, "lock_word")))
        wt = 0
        try:
            w = fld(v, "writer_thread")
            try: wt = atomic_int(w["_M_thread"])
            except Exception: wt = atomic_int(w)
        except Exception: pass
        name = sym(c["latch"])
        try:
            if int(ev("&dict_operation_lock")) == c["latch"]: name = "dict_operation_lock"
        except Exception: pass
        loc = ""
        try:
            cl = fld(v, "clocation"); loc = "%s:%d" % (cstr(int(cl["filename"])).split("/")[-1], int(cl["line"]))
        except Exception:
            try: loc = "%s:%d" % (cstr(int(fld(v, "cfile_name"))).split("/")[-1], int(fld(v, "cline")))
            except Exception: pass
        try:
            if bool(fld_int(v, "is_block_lock", default=0)):
                BT = gdb.lookup_type("buf_block_t"); off = field_path(BT, "lock")[0]
                blk = gdb.Value(c["latch"] - off).cast(BT.pointer())
                pid = fld(fld(blk, "page"), "id")
                name = "page latch of [space %d, page %d]" % (int(pid["m_space"]), int(pid["m_page_no"]))
        except Exception as ex:
            name = name or "page latch (%s)" % dbc_errtext(ex)
        st = rw_state(lw)
        r.update(name=name or "rw_lock_t 0x%x" % c["latch"], state=st,
                 text="RW-latch %s created at %s; lock_word 0x%x = %s; writer_thread 0x%x (LWP %s)" % (
                     name or "0x%x" % c["latch"], loc or "?", lw & 0xffffffff, st, wt, pmap.get(wt) or "?"))
        if rw_has_writer(lw) and wt:
            r["holder"] = pmap.get(wt); r["holder_pthread"] = wt
    else:
        v = gdb.Value(c["latch"]).cast(gdb.lookup_type("ib_mutex_t").pointer()).dereference()
        imp = v["m_impl"]; owner = 0; lid = "?"
        try: lid = str(imp["m_policy"]["m_id"])
        except Exception: pass
        try: lockw = atomic_int(imp["m_lock_word"])
        except Exception: lockw = None
        loc = ""
        try:
            pol = imp["m_policy"]; loc = "%s:%d" % (cstr(int(pol["m_filename"])).split("/")[-1], int(pol["m_line"]))
        except Exception: pass
        try:
            ow = imp["m_owner"]
            try: owner = atomic_int(ow["_M_thread"])
            except Exception: owner = atomic_int(ow)
        except Exception as ex:
            r["text_extra"] = "no m_owner in this build (%s)" % dbc_errtext(ex)
        nm = lid.replace("LATCH_ID_", "")
        r.update(name=nm, state="locked" if lockw else "not locked" if lockw == 0 else "?",
                 text="Mutex %s%s%s, lock word %s, locked by 0x%x (LWP %s)" % (
                     nm, (" " + sym(c["latch"])) if sym(c["latch"]) else "", (" created at " + loc) if loc else "",
                     lockw, owner, pmap.get(owner) or "?"))
        if owner:
            r["holder"] = pmap.get(owner); r["holder_pthread"] = owner
    return r


# ------------------------------------------------------------------------------ mutex names
def mysql_mutex_names():
    """{address: name} for well-known server mutexes (mysql_bin_log.LOCK_*, query log LOCK_log,
    Commit_stage_manager queue locks when the instance resolves)"""
    c = dbc_cache()
    if "mysql_mutex_names" in c: return c["mysql_mutex_names"]
    names = {}
    try:
        bl = ev("mysql_bin_log")
        for f in bl.type.strip_typedefs().fields():
            if f.type is not None and "mysql_mutex_t" in str(f.type.strip_typedefs()):
                names[int(bl[f.name].address)] = "mysql_bin_log." + f.name
    except Exception:
        pass
    try:
        fh = ev("query_logger")["file_log_handler"]
        if int(fh):
            for lg in ("mysql_slow_log", "mysql_log"):
                fl = fh.dereference()[lg]
                names[int(fl["LOCK_log"].address)] = "%s.LOCK_log (%s)" % (lg, cstr(int(fl["log_file_name"].address)))
    except Exception:
        pass
    c["mysql_mutex_names"] = names
    return names
