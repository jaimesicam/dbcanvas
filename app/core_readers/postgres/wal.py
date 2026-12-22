# postgres.wal — WAL positions, the control file, transaction counters and who holds back the xmin
# horizon, prepared transactions, walsenders (pg_stat_replication), replication slots, the
# walreceiver and recovery state (standby), checkpointer, archiver and autovacuum workers.
# Run: gdb -q -batch -nx -ex 'set pagination off' -x wal.py /usr/pgsql-19/bin/postgres CORE
# Verified on 19.0.1 primary (el9 aarch64), every column of pg_stat_replication and pg_replication_slots,
# insert/write/flush LSN, control file, horizon (lab 05-wal-checkpoint-replication.py). The
# checkpointer section was checked by hand; prepared transactions, walreceiver/recovery (standby) and
# autovacuum worker rows are coded from the source and not run. Address-0 statics use the .symtab path.
# @@LIB@@
# >>> postgres/_common.py
# PostgreSQL reader helpers, shared by every postgres/*.py reader. The readers carry a copy of this
# block between the `# >>> postgres/_common.py` and `# <<< postgres/_common.py` lines so each script
# stays stand-alone; app/core_readers/tests/test_d_common_sync.py checks the copies (and --fix
# rewrites them). Ported from coredump-lab-2026-12-19/postgresql/scripts (run on 19.0.1, el9 aarch64).
import struct, re, datetime, os
try:
    import gdb
except ImportError:
    gdb = None

PG_EPOCH = 946684800          # 2000-01-01 UTC; TimestampTz = microseconds since then
SHMEM_FILTER_HINT = ("coredump_filter must include anonymous shared memory (bit 1): the default 0x33 does; "
                     "with huge_pages in use the segment is a shared hugetlb mapping and needs 0x73 (bit 6)")


def pg_setup():
    for c in ("set pagination off", "set print pretty off", "set print object off", "set width 0"):
        try: gdb.execute(c, to_string=True)
        except Exception: pass


# -- statics: an -O2 -flto build can give a static debug info WITHOUT a location ("value has been
# optimized out") or with a bogus one (address 0). Their address is still in the ELF .symtab of the
# debuginfo file (also as NAME.lto_priv.N), so pev() falls back to: type from DWARF, address from .symtab.
_SYMS = None
FALLBACK = []


def elf_object_symbols(d):
    """{name: value} of every STT_OBJECT symbol with a non-zero value in a 64-bit little-endian ELF
    image (bytes); NAME.lto_priv.0 is also entered as NAME. Pure: tested with a gcc-built object."""
    out = {}
    if d[:4] != b"\x7fELF" or d[4] != 2 or d[5] != 1:
        return out
    shoff, = struct.unpack_from("<Q", d, 0x28)
    shentsize, shnum = struct.unpack_from("<HH", d, 0x3A)
    if not shoff or not shnum:
        return out
    sh = [struct.unpack_from("<IIQQQQIIQQ", d, shoff + i * shentsize) for i in range(shnum)]
    for s in sh:
        if s[1] != 2:                       # SHT_SYMTAB
            continue
        stroff = sh[s[6]][4]
        for k in range(s[5] // 24):
            nm, info, other, shndx, val, size = struct.unpack_from("<IBBHQQ", d, s[4] + k * 24)
            if (info & 0xf) != 1 or val == 0:  # STT_OBJECT
                continue
            e = d.index(b"\0", stroff + nm)
            name = d[stroff + nm:e].decode("ascii", "replace")
            out.setdefault(name, val)
            out.setdefault(name.split(".")[0], val)
    return out


def _load_syms():
    global _SYMS
    _SYMS = {}
    for o in gdb.objfiles():
        fn = o.filename or ""
        if not os.path.basename(fn).startswith("postgres") or not os.path.exists(fn):
            continue
        try:
            with open(fn, "rb") as f:
                d = f.read()
            for k, v in elf_object_symbols(d).items():
                _SYMS.setdefault(k, v)
        except Exception:
            pass


def pev(e):
    ident = re.match(r"^[A-Za-z_]\w*$", e) is not None
    try:
        v = gdb.parse_and_eval(e)
        if not v.is_optimized_out:
            if ident:
                v.fetch_lazy()      # an LTO copy of a static can carry a bogus location (address 0)
            return v
    except gdb.MemoryError:
        if not ident:
            raise
    except gdb.error as ex:
        if "optimized out" not in str(ex):
            raise
    if not ident:
        raise gdb.error("value has been optimized out: " + e)
    return evsym(e)


def evsym(e):
    """force: type from DWARF, address from the ELF .symtab"""
    if _SYMS is None:
        _load_syms()
    sym = gdb.lookup_static_symbol(e) or gdb.lookup_global_symbol(e)
    if sym is None or e not in _SYMS:
        raise gdb.error("optimized out and not in .symtab: " + e)
    if e not in FALLBACK:
        FALLBACK.append(e)
    return gdb.Value(_SYMS[e]).cast(sym.type.pointer()).dereference()


def ptr_static(name):
    """a pointer static that may read as 0 through a bogus LTO location: retry through .symtab"""
    v = pev(name)
    if int(v) == 0:
        try:
            v2 = evsym(name)
            if int(v2) != 0:
                return v2
        except Exception:
            pass
    return v


def evi(e, d=None):
    try: return int(pev(e))
    except Exception: return d


# rd(), u64(): from _lib/base.py


def atom(v):
    try: return int(v["value"])
    except Exception: return int(v)


def has(v, f):
    try: return f in [x.name for x in v.type.strip_typedefs().fields()]
    except Exception: return False


def off(tname, fname):
    for f in gdb.lookup_type(tname).strip_typedefs().fields():
        if f.name == fname: return f.bitpos // 8
    raise KeyError(tname + "." + fname)


def off_any(tname, *fnames):
    """(name, byte offset) of the first of fnames that tname has: fields renamed across versions
    (PGPROC.waitLink 18+, links up to 17). KeyError names every candidate."""
    fs = dict((f.name, f.bitpos // 8) for f in gdb.lookup_type(tname).strip_typedefs().fields())
    for n in fnames:
        if n in fs: return n, fs[n]
    raise KeyError("%s has none of %s" % (tname, ", ".join(fnames)))


def fget(v, name, d=None):
    """v[name], or d when this version's struct has no such field"""
    try: return v[name]
    except Exception: return d


def pstr(p, maxlen=1024):
    """C string at a char* / char[] gdb.Value"""
    try:
        a = int(p.address) if p.type.strip_typedefs().code == gdb.TYPE_CODE_ARRAY else int(p)
    except Exception:
        return None
    if a == 0:
        return None
    for n in (maxlen, 256, 64, 16):
        try: return rd(a, n).split(b"\0", 1)[0].decode("utf-8", "replace")
        except gdb.MemoryError: continue
    return "<unreadable 0x%x>" % a


# -- time
def ts_unix(us):
    """TimestampTz (us since 2000-01-01 UTC) -> unix seconds (float), None for 0"""
    us = int(us)
    return None if us == 0 else us / 1e6 + PG_EPOCH


def ts_text(us):
    t = ts_unix(us)
    return "" if t is None else unix_text(t)


def unix_text(t, ms=True):
    if t is None: return ""
    try:
        d = datetime.datetime(1970, 1, 1) + datetime.timedelta(seconds=float(t))
        return d.strftime("%Y-%m-%d %H:%M:%S.%f")[:-3] + "Z" if ms else d.strftime("%Y-%m-%d %H:%M:%S") + "Z"
    except Exception:
        return "?%s" % t


def lsn(x):
    x = int(x)
    return "%X/%08X" % (x >> 32, x & 0xffffffff)


def bytepos2lsn(bp, end=False, segsz=16777216, blck=8192):
    """XLogBytePosToRecPtr / XLogBytePosToEndRecPtr re-implemented (SizeOfXLogShortPHD 24, LongPHD 40)"""
    ubip = blck - 24
    ubis = (segsz // blck) * ubip - (40 - 24)
    full, left = bp // ubis, bp % ubis
    if end and left == 0:
        return full * segsz
    if left < blck - 40:
        so = left + 40
    else:
        so = blck
        left -= blck - 40
        so += (left // ubip) * blck + left % ubip + 24
    return full * segsz + so


# -- containers
def dlist(head_addr):
    """addresses of the dlist_node of every member (16+: dlist/dclist)"""
    try: cur = u64(head_addr + 8)
    except gdb.MemoryError: return
    n = 0
    while cur not in (0, head_addr) and n < 200000:
        yield cur
        cur = u64(cur + 8); n += 1


def htab_entries(htab):
    """dynahash: address of every entry (the key starts there)"""
    hctl = htab["hctl"].dereference()
    ssize = 256
    for src in (htab, hctl):
        if has(src, "ssize"): ssize = int(src["ssize"]); break
    nb = int(hctl["max_bucket"]) + 1
    d = int(htab["dir"])
    for s in range((nb + ssize - 1) // ssize):
        seg = u64(d + 8 * s)
        if seg == 0: continue
        buckets = struct.unpack("<%dQ" % ssize, rd(seg, 8 * ssize))
        for b in range(min(ssize, nb - s * ssize)):
            e = buckets[b]; n = 0
            while e and n < 100000:
                yield e + 16               # MAXALIGN(sizeof(HASHELEMENT))
                e = u64(e); n += 1


# -- names, read from the core's own tables / DWARF
def enum_name(tname, val):
    try:
        for f in gdb.lookup_type(tname).strip_typedefs().fields():
            if f.enumval == val: return f.name
    except Exception: pass
    return None


def camel(s): return "".join(w.capitalize() for w in s.split("_"))


WCLASS = {1: "LWLock", 3: "Lock", 4: "BufferPin", 5: "Activity", 6: "Client", 7: "Extension", 8: "IPC",
          9: "Timeout", 10: "IO", 11: "InjectionPoint"}


def wait_class(info):
    """uint32 wait_event_info -> (class number, class name, event id)"""
    info = int(info)
    cls = info >> 24
    return cls, WCLASS.get(cls, "class%d" % cls), info & 0xffff


def wait_event(info):
    """wait_event_info -> (type, name), names from the core (BuiltinTrancheNames, LockTagTypeNames, enums)"""
    info = int(info)
    if info == 0: return ("", "")
    cls, cname, eid = wait_class(info)
    if cls == 1:
        return (cname, tranche_name(eid))
    if cls == 3:
        try: return (cname, pstr(pev("LockTagTypeNames")[eid]))
        except Exception: return (cname, "locktag%d" % eid)
    for t in ("WaitEventActivity", "WaitEventClient", "WaitEventIPC", "WaitEventTimeout", "WaitEventIO",
              "WaitEventBufferPin", "WaitEventBuffer", "WaitEventExtension", "WaitEventInjectionPoint"):
        n = enum_name(t, info)
        if n: return (cname, camel(n.replace("WAIT_EVENT_", "")))
    return (cname, "event%d" % eid)


def tranche_name(tid):
    try:
        n = pstr(pev("BuiltinTrancheNames")[tid])
        if n: return n
    except Exception: pass
    return "tranche%d" % tid


def procs():
    """every PGPROC in use: [(procno, gdb.Value)]"""
    pg = ptr_static("ProcGlobal").dereference()
    out = []
    for i in range(int(pg["allProcCount"])):
        p = pg["allProcs"][i]
        if int(p["pid"]) != 0: out.append((i, p))
    return out


def shmem_check():
    """(True, how) when the main shared memory segment is in the core, else (False, why)"""
    try:
        pg = ptr_static("ProcGlobal")
        if int(pg) == 0:
            return False, "ProcGlobal is NULL in this process (not attached to shared memory)"
        a = int(pg.dereference()["allProcs"])
        rd(a, 64)
        return True, "ProcGlobal->allProcs at 0x%x is readable" % a
    except gdb.MemoryError as e:
        return False, "shared memory is not in this core (%s). %s" % (e, SHMEM_FILTER_HINT)
    except Exception as e:
        return False, "could not locate shared memory: %s" % e


def instance_gate(env):
    """instance readers: stop with ok:false and the reason when the segment is missing"""
    ok, why = shmem_check()
    if not ok:
        env.ok = False
        env.error(why)
        env.fact("pg_shmem", {"in_core": False, "why": why})
    return ok


def pg_facts(env):
    env.fact("engine", "postgres")
    v = None
    for nm in ("server_version_string",):
        try:
            v = pstr(pev(nm), 64)
        except Exception:
            v = None
    if v:
        env.fact("version", v)
    else:
        n = evi("server_version_num")
        if n:
            env.fact("version", "%d.%d" % (n // 10000, n % 10000))


def section(env, title, fn):
    """run one section; a failure records an error and the reader goes on"""
    try:
        fn()
        return True
    except Exception as e:
        env.error("%s: %s" % (title, str(e)[:300]))
        return False


def pg_done(env):
    if FALLBACK:
        env.note("statics with no usable DWARF location, address taken from .symtab: " + ", ".join(FALLBACK))


# -- "now": newest timestamp found (a lower bound); every since_s is relative to it
def pg_now_lower():
    best = (None, "")
    def add(t, label):
        nonlocal best
        if t and (best[0] is None or t > best[0]):
            best = (t, label)
    try:
        qsize = evi("pgstat_track_activity_query_size", 1024)
        n = (evi("BackendActivityBufferSize") or 0) // qsize or evi("MaxBackends", 0) or 0
        a = ptr_static("BackendStatusArray")
        for i in range(n):
            b = a[i]
            if not int(b["st_procpid"]): continue
            for f in ("st_proc_start_timestamp", "st_xact_start_timestamp", "st_activity_start_timestamp", "st_state_start_timestamp"):
                add(ts_unix(b[f]), "backend status %s" % f)
    except Exception: pass
    try:
        for i, p in procs(): add(ts_unix(atom(p["waitStart"])), "PGPROC.waitStart")
    except Exception: pass
    w = writer_at()
    if w:
        return (w, "the DBCanvas core writer's wall clock when it stopped the process")
    try:
        w = ptr_static("WalSndCtl").dereference()
        for k in range(evi("max_wal_senders", 0)):
            s = w["walsnds"][k]
            if int(s["pid"]): add(ts_unix(s["replyTime"]), "walsender replyTime (the standby's clock)")
    except Exception: pass
    return best


# -- pure: blocking graph (same rule as pg_blocking_pids)
LOCKMODES = ["-", "AccessShare", "RowShare", "RowExclusive", "ShareUpdateExclusive", "Share",
             "ShareRowExclusive", "Exclusive", "AccessExclusive"]
DEFAULT_CONFLICTS = {1: {8}, 2: {7, 8}, 3: {5, 6, 7, 8}, 4: {4, 5, 6, 7, 8}, 5: {3, 4, 6, 7, 8},
                     6: {3, 4, 5, 6, 7, 8}, 7: {2, 3, 4, 5, 6, 7, 8}, 8: {1, 2, 3, 4, 5, 6, 7, 8}}


def modes_text(mask):
    return ",".join(LOCKMODES[m] for m in range(1, 9) if mask & (1 << m)) or "-"


def blocking_graph(locks, conf=None):
    """locks: [{"tag": str, "holders": [(pid, holdMask, groupLeader)], "waiters": [(pid, mode, waitStart, groupLeader)]}]
    -> (blocked {pid: [(blocker pid, reason)]}, why {pid: (tag, mode name, waitStart)}, roots [pid], cycle members)"""
    conf = conf or DEFAULT_CONFLICTS
    blocked, why = {}, {}
    for L in locks:
        holders, waiters = L["holders"], L["waiters"]
        for qi, (pid, wmode, ws, gl) in enumerate(waiters):
            bl = []
            for hpid, hm, hgl in holders:
                if hpid != pid and hgl != gl and any(hm & (1 << c) for c in conf.get(wmode, ())):
                    bl.append((hpid, "holds " + modes_text(hm)))
            for apid, amode, aws, agl in waiters[:qi]:
                if agl != gl and amode in conf.get(wmode, ()):
                    bl.append((apid, "ahead in queue, wants " + LOCKMODES[amode]))
            blocked[pid] = bl
            why[pid] = (L["tag"], LOCKMODES[wmode], ws)
    allb = set(b for v in blocked.values() for b, r in v)
    roots = sorted(b for b in allb if b not in blocked)
    cycle = sorted(allb) if blocked and not roots and allb else []
    return blocked, why, roots, cycle


def behind_count(blocked, root):
    """distinct pids waiting on root, directly or transitively"""
    rev = {}
    for w, bl in blocked.items():
        for b, r in bl:
            rev.setdefault(b, set()).add(w)
    seen, todo = set(), [root]
    while todo:
        x = todo.pop()
        for w in rev.get(x, ()):
            if w not in seen and w != root:
                seen.add(w); todo.append(w)
    return len(seen)


def tree_lines(blocked, roots):
    lines = []
    def walk(pid, depth, seen):
        lines.append("%s%d" % ("    " * depth + ("`- " if depth else ""), pid) + ("   [ROOT]" if depth == 0 else ""))
        for w in sorted(blocked):
            if any(b == pid for b, r in blocked[w]) and (pid, w) not in seen:
                seen.add((pid, w)); walk(w, depth + 1, seen)
    for r in roots:
        walk(r, 0, set())
    return lines


# -- pure: secrets in settings
_GUC_SECRET = re.compile(r"(^|_)(password|passwd|secret|passphrase)($|_)")
_GUC_NOT_SECRET = {"password_encryption", "ssl_passphrase_command_supports_reload", "krb_caseins_users"}


def guc_is_secret(name):
    n = name.lower()
    if n in _GUC_NOT_SECRET: return False
    if n == "ssl_passphrase_command": return True
    return bool(_GUC_SECRET.search(n))


def mask_value(s, label=None):
    if not s: return "(empty)"
    # a ref the app can reveal (spec 12), in a run by the app only (_lib/base.dbc_secret_ref)
    ref = globals()["dbc_secret_ref"](label, s) if "dbc_secret_ref" in globals() else None
    return "******** (set, %d bytes)" % len(s) if not ref else "******** (set, %d bytes, ref %s)" % (len(s), ref)


def _pg_hide(value, label, bare):
    """one secret: masked() from _lib/mask.py when inlined ("******** (set, N bytes[, ref sN])"; the
    ref, in a run by the app, is what Reveal answers), else BARE (loaded on its own)"""
    mk = globals().get("masked")
    if mk is None:
        return bare
    if globals().get("dbc_raw") and dbc_raw():
        return value
    return mk(value, label)


def mask_conninfo(s):
    """password=… in a conninfo (and user:password@ in a postgresql:// URI) masked"""
    def one(m):
        lit = m.group(2)
        val = lit[1:-1].replace("\\'", "'").replace("\\\\", "\\") if len(lit) > 1 and lit[0] == lit[-1] == "'" else lit
        return m.group(1) + _pg_hide(val, "conninfo password", "********")
    s = re.sub(r"(password\s*=\s*)('(?:[^'\\]|\\.)*'|\S+)", one, s or "")
    if globals().get("mask_url") and "://" in s:
        s = mask_url(s)
    return s


def mask_statement(s):
    """literal passwords in statement text (ALTER/CREATE ROLE|USER ... PASSWORD '...')"""
    if not s: return s
    def one(m):
        lit = m.group(2)
        if len(lit) > 1 and lit[0] == lit[-1] == "'":
            return m.group(1) + "'" + _pg_hide(lit[1:-1].replace("''", "'"), "statement: PASSWORD", "********") + "'"
        return m.group(1) + "'" + _pg_hide(lit, "statement: PASSWORD", "********") + "'"
    s = re.sub(r"(?i)(\bPASSWORD\s+)('(?:[^']|'')*'|\S+)", one, s)
    return mask_conninfo(s)


def have_types():
    try:
        gdb.lookup_type("PGPROC")
        return True
    except Exception:
        return False


NO_TYPES = ("PostgreSQL types are not loaded: not a postgres process, or its debug information is missing "
            "(install the server's debuginfo package, e.g. percona-postgresqlNN-server-debuginfo)")


def pg_run(rid, body, instance=True, need_types=True):
    """the frame of every postgres reader: facts, types and shared-memory gates, errors, one emit"""
    env = Env(rid)
    try:
        pg_setup()
        try: pg_facts(env)
        except Exception as e: env.error("version: %s" % e)
        if need_types and not have_types():
            env.ok = False
            env.error(NO_TYPES)
            env.fact("needs", "types")
        elif not instance or instance_gate(env):
            body(env)
    except Exception as e:
        env.ok = False
        env.error("%s: %s" % (type(e).__name__, str(e)[:400]))
    pg_done(env)
    emit(env)
    return env


# -- settings (GUC): the non-default list, as this process had it
GUC_UNITS = {0x01000000: "kB", 0x02000000: "8kB", 0x03000000: "8kB(wal)", 0x04000000: "MB", 0x05000000: "B",
             0x10000000: "ms", 0x20000000: "s", 0x30000000: "min"}


def guc_unit(flags):
    return GUC_UNITS.get(flags & 0x0f000000) or GUC_UNITS.get(flags & 0xf0000000) or ""


def guc_value(g):
    vt = str(g["vartype"])
    key = {"PGC_BOOL": "bool", "PGC_INT": "int", "PGC_REAL": "real", "PGC_STRING": "string", "PGC_ENUM": "enum"}[vt]
    try: sub = g["_" + key]                                  # 19: anonymous union inside config_generic
    except gdb.error: sub = g.address.cast(gdb.lookup_type("struct config_" + key).pointer()).dereference()   # up to 18
    var = sub["variable"]
    if int(var) == 0: return "?"
    v = var.dereference()
    if key == "bool": return "on" if int(v) else "off"
    if key == "int": return str(int(v))
    if key == "real": return "%g" % float(v)
    if key == "string": return pstr(v, 2000) or ""
    o = sub["options"]; k = 0
    while int(o[k]["name"]) and k < 64:
        if int(o[k]["val"]) == int(v): return pstr(o[k]["name"])
        k += 1
    return str(int(v))


def guc_rows():
    """(rows, how): settings not at their default, masked"""
    CG = gdb.lookup_type("struct config_generic")
    gens = []
    try:
        o = off("struct config_generic", "nondef_link")
        for n in dlist(int(pev("guc_nondef_list").address)):
            gens.append(gdb.Value(n - o).cast(CG.pointer()).dereference())
        how = "guc_nondef_list (16+)"
    except Exception:
        gv = pev("guc_variables"); how = "guc_variables[] (up to 15)"
        for k in range(evi("num_guc_variables", 0)):
            g = gv[k].dereference()
            if str(g["source"]) != "PGC_S_DEFAULT": gens.append(g)
    rows = []
    for g in gens:
        name = pstr(g["name"]) or "?"
        try: val = guc_value(g)
        except Exception as e: val = "<%s>" % str(e)[:60]
        if guc_is_secret(name): val = mask_value(val, name)
        val = mask_conninfo(val)
        sf = pstr(g["sourcefile"])
        rows.append({"name": name, "setting": val, "unit": guc_unit(int(g["flags"])),
                     "source": str(g["source"]).replace("PGC_S_", "").lower(),
                     "sourcefile": ("%s:%d" % (sf, int(g["sourceline"]))) if sf else ""})
    rows.sort(key=lambda r: r["name"])
    return rows, how


SIGNALS = {1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP", 6: "SIGABRT", 7: "SIGBUS", 8: "SIGFPE",
           9: "SIGKILL", 10: "SIGUSR1", 11: "SIGSEGV", 12: "SIGUSR2", 13: "SIGPIPE", 14: "SIGALRM", 15: "SIGTERM"}
# <<< postgres/_common.py

RID = "postgres.wal"


def body(env):
    segsz = evi("wal_segment_size", 16777216)
    now, nowsrc = pg_now_lower()
    facts = {}

    def xlog():
        x = ptr_static("XLogCtl").dereference()
        bp = int(x["Insert"]["CurrBytePos"])
        ins = bytepos2lsn(bp, True, segsz)
        kv = [("insert position", lsn(ins))]
        for f, lab in (("logInsertResult", "copied up to"), ("logWriteResult", "written (pg_current_wal_lsn)"), ("logFlushResult", "flushed (pg_current_wal_flush_lsn)")):
            if has(x, f): kv.append((lab, lsn(atom(x[f]))))
        if has(x, "LogwrtResult"):
            kv.append(("written / flushed", "%s / %s" % (lsn(x["LogwrtResult"]["Write"]), lsn(x["LogwrtResult"]["Flush"]))))
        kv.append(("requested write / flush", "%s / %s" % (lsn(x["LogwrtRqst"]["Write"]), lsn(x["LogwrtRqst"]["Flush"]))))
        kv.append(("RedoRecPtr", lsn(x["RedoRecPtr"])))
        kv.append(("replication slot min LSN", lsn(x["replicationSlotMinLSN"])))
        kv.append(("last segment switch", "%s at %s" % (lsn(x["lastSegSwitchLSN"]), unix_text(int(x["lastSegSwitchTime"]) or None, False))))
        kv.append(("recovery state / timeline", "%s / %d" % (str(x["SharedRecoveryState"]), int(x["InsertTimeLineID"]))))
        dist = (ins - int(x["RedoRecPtr"])) / 1048576.0
        kv.append(("WAL since the last redo point", "%.1f MB" % dist))
        facts.update({"insert_lsn": lsn(ins), "redo_distance_mb": round(dist, 1)})
        env.section_kv("Instance: WAL (XLogCtl)", kv)
    section(env, "XLogCtl", xlog)

    def control():
        c = ptr_static("ControlFile").dereference(); k = c["checkPointCopy"]
        kv = [("system identifier", str(int(c["system_identifier"]))),
              ("cluster state", str(c["state"])),
              ("pg_control updated", unix_text(int(c["time"]) or None, False)),
              ("latest checkpoint", "%s, redo %s, timeline %d, at %s" % (lsn(c["checkPoint"]), lsn(k["redo"]), int(k["ThisTimeLineID"]), unix_text(int(k["time"]) or None, False))),
              ("in that checkpoint", "nextXid %d, oldestXid %d (db %d), oldestActiveXid %d, nextOid %d, nextMulti %d" % (
                  int(k["nextXid"]["value"]) & 0xffffffff, int(k["oldestXid"]), int(k["oldestXidDB"]), int(k["oldestActiveXid"]), int(k["nextOid"]), int(k["nextMulti"]))),
              ("minRecoveryPoint", lsn(c["minRecoveryPoint"])),
              ("recorded settings", "wal_level %d, max_connections %d, max_wal_senders %d, max_prepared_xacts %d, checksums %d, catalog %d" % (
                  int(c["wal_level"]), int(c["MaxConnections"]), int(c["max_wal_senders"]), int(c["max_prepared_xacts"]), int(c["data_checksum_version"]), int(c["catalog_version_no"])))]
        facts["cluster_state"] = str(c["state"])
        env.section_kv("Instance: control file (in-memory pg_control)", kv)
    section(env, "ControlFile", control)

    def xacts():
        try: v = ptr_static("TransamVariables").dereference()
        except Exception: v = ptr_static("ShmemVariableCache").dereference()
        nx = int(v["nextXid"]["value"]); cur = nx & 0xffffffff
        kv = [("nextXid", "%d (epoch %d)" % (cur, nx >> 32)),
              ("oldestXid", "%d in db %d, age %d" % (int(v["oldestXid"]), int(v["oldestXidDB"]), cur - int(v["oldestXid"]))),
              ("limits", "vacuum forced at %d, warn %d, stop %d, wrap %d" % (int(v["xidVacLimit"]), int(v["xidWarnLimit"]), int(v["xidStopLimit"]), int(v["xidWrapLimit"]))),
              ("xids to wraparound stop", int(v["xidStopLimit"]) - cur if int(v["xidStopLimit"]) > cur else (int(v["xidStopLimit"]) + (1 << 32) - cur))]
        env.section_kv("Instance: transaction counters", kv)
        cand = []
        for i, p in procs():
            for f in ("xmin", "xid"):
                val = int(p[f])
                if val: cand.append({"value": val, "pid": int(p["pid"]), "field": f, "datid": int(p["databaseId"]), "age": cur - val,
                                     "vacuum": bool(int(p["statusFlags"]) & 2) if has(p, "statusFlags") else False})
        pa = ptr_static("procArray").dereference()
        for f, lab in (("replication_slot_xmin", "replication slot xmin"), ("replication_slot_catalog_xmin", "replication slot catalog_xmin")):
            val = int(pa[f])
            if val: cand.append({"value": val, "pid": None, "field": lab, "datid": None, "age": cur - val, "vacuum": False})
        cand.sort(key=lambda r: r["value"])
        env.section_table("Instance: who holds back the xmin horizon (oldest first)", [("value", "xid"), ("field", "As"), ("pid", "PID"), ("datid", "DB"), ("age", "Age")], cand[:12])
        if cand: facts["horizon"] = {"xid": cand[0]["value"], "pid": cand[0]["pid"], "as": cand[0]["field"], "age": cand[0]["age"]}
    section(env, "transactions", xacts)

    def twophase():
        t = ptr_static("TwoPhaseState")
        if int(t) == 0:
            env.section_kv("Instance: prepared transactions", [("prepared transactions", "TwoPhaseState not allocated")]); return
        t = t.dereference(); rows = []
        for k in range(int(t["numPrepXacts"])):
            g = t["prepXacts"][k].dereference()
            rows.append({"gid": pstr(g["gid"], 200), "xid": int(g["xid"]) if has(g, "xid") else int(g["fxid"]["value"]) & 0xffffffff,
                         "prepared": ts_text(g["prepared_at"]), "owner": int(g["owner"]), "valid": bool(int(g["valid"]))})
        env.section_table("Instance: prepared transactions", [("gid", "GID"), ("xid", "xid"), ("prepared", "Prepared at"), ("owner", "Owner oid"), ("valid", "Valid")], rows)
    section(env, "TwoPhaseState", twophase)

    def walsenders():
        w = ptr_static("WalSndCtl").dereference(); n = evi("max_wal_senders", 0); rows = []
        for k in range(n):
            s = w["walsnds"][k]
            if int(s["pid"]) == 0: continue
            r = {"pid": int(s["pid"]), "state": str(s["state"]).replace("WALSNDSTATE_", "").lower(),
                 "sent": lsn(s["sentPtr"]), "write": lsn(s["write"]), "flush": lsn(s["flush"]), "replay": lsn(s["apply"]),
                 "write_lag_ms": int(s["writeLag"]) / 1000.0 if int(s["writeLag"]) >= 0 else None,
                 "flush_lag_ms": int(s["flushLag"]) / 1000.0 if int(s["flushLag"]) >= 0 else None,
                 "replay_lag_ms": int(s["applyLag"]) / 1000.0 if int(s["applyLag"]) >= 0 else None,
                 "sync_priority": int(s["sync_standby_priority"]), "reply_time": ts_text(s["replyTime"])}
            rows.append(r)
            env.node("backend:%d" % r["pid"], "backend", "walsender pid %d" % r["pid"], sub=r["state"], pid=r["pid"])
        env.section_table("Instance: walsenders (pg_stat_replication)", [("pid", "PID"), ("state", "State"), ("sent", "Sent"), ("write", "Write"), ("flush", "Flush"),
                          ("replay", "Replay"), ("write_lag_ms", "Write lag ms"), ("flush_lag_ms", "Flush lag ms"), ("replay_lag_ms", "Replay lag ms"),
                          ("sync_priority", "Sync priority"), ("reply_time", "Reply time")], rows)
        try:
            env.note("sync rep confirmed write/flush/apply: %s" % [lsn(w["lsn"][k]) for k in range(3)])
        except Exception: pass
        facts["walsenders"] = len(rows)
        # synchronous replication waiters: PGPROC.syncRepState, waitLSN
        for i, p in procs():
            try:
                if has(p, "syncRepState") and int(p["syncRepState"]) == 1:
                    pid = int(p["pid"]); obj = "obj:synchronous standby confirmation"
                    env.node(obj, "object", "synchronous standby confirmation", why="the standbys listed in Instance: walsenders")
                    env.node("backend:%d" % pid, "backend", "pid %d" % pid, pid=pid)
                    env.edge("backend:%d" % pid, obj, "replication", "commit waits for a synchronous standby to confirm %s" % lsn(p["waitLSN"]), None)
            except Exception: pass
    section(env, "WalSndCtl", walsenders)

    def slots():
        r = ptr_static("ReplicationSlotCtl").dereference(); n = evi("max_replication_slots", 0)
        P = dict((i, int(p["pid"])) for i, p in procs()); rows = []
        for k in range(n):
            s = r["replication_slots"][k]
            if not int(s["in_use"]): continue
            d = s["data"]
            if has(s, "active_proc"):
                ap = int(s["active_proc"]); act = P.get(ap, 0) if 0 <= ap < (1 << 31) else 0
            else:
                act = int(s["active_pid"])
            rows.append({"slot": pstr(d["name"]["data"], 64), "plugin": pstr(d["plugin"]["data"], 64) or "(physical)", "persistency": str(d["persistency"]),
                         "active_pid": act or None, "xmin": int(d["xmin"]) or None, "catalog_xmin": int(d["catalog_xmin"]) or None,
                         "restart_lsn": lsn(d["restart_lsn"]), "confirmed_flush": lsn(d["confirmed_flush"]),
                         "invalidated": str(d["invalidated"]) if has(d, "invalidated") else "",
                         "inactive_since": ts_text(s["inactive_since"]) if has(s, "inactive_since") else ""})
        env.section_table("Instance: replication slots (pg_replication_slots)", [("slot", "Slot"), ("plugin", "Plugin"), ("active_pid", "Active PID"),
                          ("xmin", "xmin"), ("catalog_xmin", "catalog_xmin"), ("restart_lsn", "Restart LSN"), ("confirmed_flush", "Confirmed flush"),
                          ("invalidated", "Invalidated"), ("inactive_since", "Inactive since")], rows)
        facts["slots"] = len(rows)
    section(env, "ReplicationSlotCtl", slots)

    def receiver():
        w = ptr_static("WalRcv")
        if int(w) == 0: return
        w = w.dereference()
        st = str(w["walRcvState"])
        kv = [("walreceiver", "pid %d, %s" % (int(w["pid"]), st))]
        if int(w["pid"]):
            kv += [("receive start / flushed / latest end", "%s / %s / %s" % (lsn(w["receiveStart"]), lsn(atom(w["flushedUpto"])), lsn(w["latestWalEnd"]))),
                   ("last message received", ts_text(w["lastMsgReceiptTime"])),
                   ("sender", "%s:%d slot %s" % (pstr(w["sender_host"], 64), int(w["sender_port"]), pstr(w["slotname"], 64))),
                   ("conninfo", mask_conninfo(pstr(w["conninfo"], 1024) or ""))]
        try:
            rc = ptr_static("XLogRecoveryCtl")
            if int(rc):
                r = rc.dereference()
                kv.append(("recovery replayed up to", "%s (timeline %d), last replayed commit %s" % (lsn(r["lastReplayedEndRecPtr"]), int(r["lastReplayedTLI"]), ts_text(r["recoveryLastXTime"]))))
                kv.append(("recovery pause state", str(r["recoveryPauseState"])))
        except Exception as e:
            kv.append(("recovery", "", "absent", str(e)[:120]))
        env.section_kv("Instance: walreceiver and recovery (standby)", kv)
    section(env, "WalRcv", receiver)

    def background():
        kv = []
        try:
            c = ptr_static("CheckpointerShmem").dereference()
            started, done_ = int(c["ckpt_started"]), int(c["ckpt_done"])
            kv.append(("checkpointer", "pid %s, started %d, done %d, failed %d, flags 0x%x%s" % (
                int(c["checkpointer_pid"]) if has(c, "checkpointer_pid") else "?", started, done_, int(c["ckpt_failed"]), int(c["ckpt_flags"]),
                ": a checkpoint is IN PROGRESS" if started != done_ else "")))
            kv.append(("fsync requests queued", "%d of %d" % (int(c["num_requests"]), int(c["max_requests"]))))
            facts["checkpoint_in_progress"] = started != done_
        except Exception as e: kv.append(("checkpointer", "", "absent", str(e)[:120]))
        try:
            a = ptr_static("PgArch").dereference(); kv.append(("archiver", "pgprocno %d" % int(a["pgprocno"])))
        except Exception as e: kv.append(("archiver", "", "absent", str(e)[:120]))
        try:
            a = ptr_static("AutoVacuumShmem").dereference(); n = 0
            oW = off("WorkerInfoData", "wi_links"); WP = gdb.lookup_type("WorkerInfoData").pointer()
            for node in dlist(int(a["av_runningWorkers"].address)):
                w = gdb.Value(node - oW).cast(WP).dereference(); n += 1
                kv.append(("autovacuum worker", "pid %d db %d table oid %d since %s" % (int(w["wi_proc"]["pid"]) if int(w["wi_proc"]) else 0, int(w["wi_dboid"]), int(w["wi_tableoid"]), ts_text(w["wi_launchtime"]))))
            kv.append(("autovacuum launcher", "pid %d, %d workers running" % (int(a["av_launcherpid"]), n)))
        except Exception as e: kv.append(("autovacuum", "", "absent", str(e)[:120]))
        env.section_kv("Instance: checkpointer, archiver, autovacuum", kv)
    section(env, "background processes", background)

    env.fact("pg_wal", facts)
    if now:
        env.time("lower", now, "newest timestamp in shared memory: " + nowsrc)


if __name__ == "__main__":
    pg_run(RID, body)
