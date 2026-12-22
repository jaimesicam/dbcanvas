# postgres.shmem — is PostgreSQL's main shared memory segment in this core? It decides whether the
# Instance scope (sessions, locks, WAL, replication of the whole server) can be read from the core of
# one process, or only This process (signal, statement, plan, memory) can.
# Run: gdb -q -batch -nx -ex 'set pagination off' -x shmem.py /usr/pgsql-19/bin/postgres CORE
# Verified on Percona Distribution for PostgreSQL 19.0.1 (el9 aarch64), gdb 17.2, kernel core of a
# client backend (lab 2026-12-19, 01-shmem-in-core.py).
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

RID = "postgres.shmem"
# PostgreSQL's ShmemType: SHMEM_TYPE_WINDOWS 0, SHMEM_TYPE_SYSV 1, SHMEM_TYPE_MMAP 2 (P-10: 2 read
# as "windows"); the names are read from the core's DWARF when it has them (enum_name)
ENUMS = {"shared_memory_type": {0: "windows", 1: "sysv", 2: "mmap"},
         "huge_pages": {0: "off", 1: "on", 2: "try", 3: "unknown"},
         "huge_pages_status": {0: "off", 1: "on", 2: "try", 3: "unknown"}}


def readable_why(a, n=8):
    try:
        rd(a, n)
        return True, ""
    except Exception as e:
        return False, str(e)


def body(env):
    settings = []
    for n in ("shared_memory_type", "huge_pages", "huge_pages_status", "NBuffers", "MaxBackends", "MaxConnections"):
        v = evi(n)
        if v is None:
            settings.append((n, "", "absent", "not readable in this core"))
        else:
            dw = enum_name("ShmemType", v) if n == "shared_memory_type" else None
            settings.append((n, dw.replace("SHMEM_TYPE_", "").lower() if dw else ENUMS.get(n, {}).get(v, v)))
    env.section_kv("This process: shared memory as it saw it", settings)

    rows = []
    def probe(name, get, length=8):
        try:
            a = int(get())
        except Exception as e:
            rows.append({"what": name, "address": "", "in_core": "unknown", "detail": str(e)[:160]})
            return None
        ok, why = readable_why(a, length) if a else (False, "NULL")
        rows.append({"what": name, "address": "0x%x" % a, "in_core": "yes" if ok else "no", "detail": why})
        return a if ok else None

    anon = probe("AnonymousShmem (mmap'd main segment)", lambda: ptr_static("AnonymousShmem"))
    probe("UsedShmemSegAddr (SysV stub)", lambda: ptr_static("UsedShmemSegAddr"))
    probe("BackendStatusArray", lambda: ptr_static("BackendStatusArray"))
    probe("BackendActivityBuffer", lambda: ptr_static("BackendActivityBuffer"))
    probe("ProcGlobal->allProcs", lambda: ptr_static("ProcGlobal").dereference()["allProcs"])
    probe("LockMethodLockHash->hctl", lambda: ptr_static("LockMethodLockHash")["hctl"])
    probe("XLogCtl", lambda: ptr_static("XLogCtl"))
    probe("ControlFile", lambda: ptr_static("ControlFile"))
    probe("BufferDescriptors", lambda: ptr_static("BufferDescriptors"))
    blocks = probe("BufferBlocks (first page)", lambda: ptr_static("BufferBlocks"))
    env.section_table("Instance: structures a diagnosis needs", [("what", "Structure"), ("address", "Address"), ("in_core", "In the core"), ("detail", "Detail")], rows)

    kv = []
    size = evi("AnonymousShmemSize", 0)
    if size:
        kv.append(("AnonymousShmemSize", "%d bytes (%.1f MB)" % (size, size / 1048576.0)))
    else:
        kv.append(("AnonymousShmemSize", "", "absent", "reads 0 on LTO builds; the size is in the core's program headers"))
    nb = evi("NBuffers", 0)
    sampled = None
    if blocks and nb:
        bad = 0; step = max(1, nb // 512); n = 0
        for i in range(0, nb, step):
            n += 1
            try: rd(blocks + i * 8192, 16)
            except Exception: bad += 1
        sampled = (n, bad)
        kv.append(("shared_buffers pages sampled", "%d of %d unreadable (every %d pages)" % (bad, n, step)))
    if anon and size:
        ok, why = readable_why(anon + size - 8)
        kv.append(("last bytes of the main segment", "readable" if ok else "NOT in the core: " + why))
    dsm = []
    try:
        for l in gdb.execute("info proc mappings", to_string=True).splitlines():
            if "/dev/shm/PostgreSQL" in l:
                dsm.append(l.split()[-1])
    except Exception:
        pass
    if dsm:
        kv.append(("DSM segments (/dev/shm)", "%d, not in the core (file-backed shared mappings): %s" % (len(dsm), ", ".join(dsm[:5])), "inferred",
                   "coredump_filter 0x33 excludes file-backed shared mappings; parallel-query state lives there"))
    env.section_kv("Instance: segment", kv)

    ok, why = shmem_check()
    if not ok and why.startswith("could not locate"):
        env.ok = False
        env.error(why)
    fact = {"in_core": ok, "why": why}
    if sampled: fact["sampled_pages"], fact["unreadable_pages"] = sampled
    env.fact("pg_shmem", fact)
    if ok:
        env.text("Instance: verdict", "The main shared memory segment is in this core: the Instance scope (every session, lock, "
                 "transaction, WAL position and replication slot of the server) can be read from it. "
                 "It is an unlocked point-in-time copy: an entry can be mid-update.")
    else:
        env.text("Instance: verdict", "Only This process can be read: " + why)
        env.field("instance_scope", "absent", why)
    env.note("A PostgreSQL core is a copy of the database: shared_buffers holds table data and cached pg_authid rows "
             "(SCRAM verifiers); treat it as secret.")
    env.note("Only the signalled backend dumps; an abort of one backend restarts the whole instance (crash recovery).")


if __name__ == "__main__":
    pg_run(RID, body, instance=False)
