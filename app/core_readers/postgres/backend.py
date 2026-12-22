# postgres.backend — the cored process itself: who it is, the signal and its sender, the statement,
# the plan-state tree with the node on the stack and its progress (sort runs, hash table, scan
# block), transaction and snapshot, the memory-context tree (MemoryContextStats without calling into
# the process), the error being raised, its session-level settings and the LWLocks it holds.
# Run: gdb -q -batch -nx -ex 'set pagination off' -x backend.py /usr/pgsql-19/bin/postgres CORE
# Verified on 19.0.1 (el9 aarch64), a client backend killed with SIGABRT during a sort over a hash
# join (lab 04-cored-backend.py): Agg/Sort/HashJoin/SeqScan/Hash/IndexScan; 134 contexts, 58.7 MB.
# Append/MergeAppend/SubqueryScan children and bind parameters coded, not exercised.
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

RID = "postgres.backend"


def type_near(name, funcs):
    """a type gdb's global lookup misses (P-11: "No type named HeapScanDescData" on PG 17, the type
    lives only in heapam.c's unit): looked up in the block of a function of that unit"""
    for n in (name, "struct " + name):
        try: return gdb.lookup_type(n)
        except Exception: pass
    for fn in funcs:
        try:
            sym = gdb.lookup_global_symbol(fn) or gdb.lookup_static_symbol(fn)
            if sym is None: continue
            blk = gdb.block_for_pc(int(sym.value().address))
            for n in (name, "struct " + name):
                try: return gdb.lookup_type(n, blk)
                except Exception: pass
        except Exception:
            continue
    raise gdb.error("No type named %s (also not in the blocks of %s)" % (name, ", ".join(funcs)))


def frames():
    f = gdb.newest_frame(); i = 0
    while f is not None and i < 200:
        yield i, f
        try: f = f.older()
        except gdb.error: break
        i += 1


def node_detail(ps, tag):
    d = []
    T = gdb.lookup_type(tag[2:])
    n = ps.cast(T.pointer()).dereference()
    if tag == "T_SortState":
        d.append("sort_Done=%d bounded=%d" % (int(n["sort_Done"]), int(n["bounded"])))
        st = n["tuplesortstate"]
        if int(st):
            st = st.cast(gdb.lookup_type("struct Tuplesortstate").pointer()).dereference()
            d.append("tuplesort %s, %d tuples in memory, %d runs on tape, allowed %d kB, available %d kB" % (
                str(st["status"]), int(st["memtupcount"]), int(st["currentRun"]), int(st["allowedMem"]) // 1024, int(st["availMem"]) // 1024))
    elif tag == "T_HashJoinState":
        js = int(n["hj_JoinState"])
        d.append("join state %s" % {1: "build hash table", 2: "need new outer", 3: "scan bucket", 4: "fill outer tuple",
                                    5: "fill inner tuples", 6: "need new batch"}.get(js, js))
        ht = n["hj_HashTable"]
        if int(ht):
            ht = ht.dereference()
            d.append("hash table %d buckets, batch %d of %d, %.0f tuples, %d kB (peak %d kB)" % (
                int(ht["nbuckets"]), int(ht["curbatch"]), int(ht["nbatch"]), float(ht["totalTuples"]), int(ht["spaceUsed"]) // 1024, int(ht["spacePeak"]) // 1024))
    elif tag in ("T_SeqScanState", "T_IndexScanState", "T_IndexOnlyScanState", "T_BitmapHeapScanState", "T_SampleScanState", "T_TidScanState"):
        ss = n["ss"]; rel = ss["ss_currentRelation"]
        if int(rel): d.append("relation %s (oid %d)" % (pstr(rel["rd_rel"]["relname"]["data"], 64), int(rel["rd_id"])))
        sd = ss["ss_currentScanDesc"]
        if int(sd) and tag == "T_SeqScanState":
            h = sd.cast(type_near("HeapScanDescData", ("heap_getnextslot", "heapgettup", "heap_beginscan")).pointer()).dereference()
            nb, cb, sb = int(h["rs_nblocks"]), int(h["rs_cblock"]), int(h["rs_startblock"])
            if cb == 0xffffffff: d.append("heap scan not started or finished (%d blocks)" % nb)
            elif nb: d.append("heap scan at block %d of %d (%.1f%%)" % (cb, nb, 100.0 * ((cb - sb) % nb) / nb))
    elif tag == "T_AggState":
        d.append("strategy %s, %d aggregates, done=%d" % (str(n["aggstrategy"]), int(n["numaggs"]), int(n["agg_done"])))
    elif tag == "T_ModifyTableState":
        d.append("operation %s" % str(n["operation"]))
    return "; ".join(d)


def children(ps, tag):
    out = []
    try:
        T = gdb.lookup_type(tag[2:]); n = ps.cast(T.pointer()).dereference()
        for arr, cnt in (("appendplans", "as_nplans"), ("mergeplans", "ms_nplans"), ("bitmapplans", "nplans")):
            if has(n, arr):
                for k in range(int(n[cnt])): out.append(n[arr][k])
        for one in ("subplan", "cteplanstate"):
            if has(n, one) and int(n[one]): out.append(n[one])
    except Exception: pass
    for side in ("lefttree", "righttree"):
        c = ps.dereference()[side]
        if int(c): out.append(c)
    return out


def body(env):
    typed = have_types()
    if not typed:
        env.note(NO_TYPES + ". Without them: signal, named stack and the statement text only.")
    me = evi("MyProcPid")
    if me is None:
        try: me = int(gdb.parse_and_eval("(int)MyProcPid"))
        except Exception:
            try: me = gdb.selected_inferior().pid or None
            except Exception: me = None
    ident = []
    def add(label, fn, why_absent=None):
        try:
            v = fn()
            ident.append((label, v) if v not in (None, "") else (label, "", "absent", why_absent or "empty"))
        except Exception as e:
            ident.append((label, "", "absent", str(e)[:120]))
    add("pid", lambda: me)
    add("backend type", lambda: str(pev("MyBackendType")).replace("B_", "").lower())
    add("process title", lambda: pstr(pev("ps_buffer"), 256))
    add("user / database / client", lambda: "%s / %s / %s" % (pstr(pev("MyProcPort")["user_name"]), pstr(pev("MyProcPort")["database_name"]), pstr(pev("MyProcPort")["remote_host"])))
    add("application_name", lambda: pstr(pev("application_name")))
    add("backend start", lambda: ts_text(pev("MyStartTimestamp")))
    add("transaction start", lambda: ts_text(pev("xactStartTimestamp")))
    add("statement start", lambda: ts_text(pev("stmtStartTimestamp")))
    add("interrupt holdoff / critical section", lambda: "%s / %s" % (evi("InterruptHoldoffCount"), evi("CritSectionCount")))
    proc = {"pid": me}
    try: proc["start_ts"] = unix_text(ts_unix(pev("MyStartTimestamp")))
    except Exception: pass
    try: proc["exe"] = gdb.current_progspace().filename
    except Exception: pass
    env.fact("process", proc)

    try:
        s = pev("$_siginfo"); no = int(s["si_signo"]); code = int(s["si_code"])
        if no == 0:
            raise ValueError("si_signo 0: no signal (a live core written by gcore or the DBCanvas core writer)")
        sig = {"no": no, "name": SIGNALS.get(no, "signal %d" % no), "code": code}
        if code <= 0:
            sp = int(s["_sifields"]["_kill"]["si_pid"])
            sig.update({"sender_pid": sp, "sender_uid": int(s["_sifields"]["_kill"]["si_uid"]), "self": sp == me})
            txt = "%s sent by pid %d (uid %d)%s" % (sig["name"], sp, sig["sender_uid"], " (itself: abort())" if sp == me else ": not a fault of the server's own")
        else:
            sig["addr"] = "0x%x" % int(s["_sifields"]["_sigfault"]["si_addr"]); sig["self"] = True
            txt = "%s code %d at address %s (a fault)" % (sig["name"], code, sig["addr"])
        env.fact("signal", sig)
        ident.append(("signal", txt))
    except Exception as e:
        if isinstance(e, ValueError):
            ident.append(("signal", "none", "read", str(e)))
        else:
            ident.append(("signal", "", "absent", "$_siginfo: %s" % str(e)[:120]))
    env.section_kv("This process: identity and signal", ident)

    q = []
    try: q.append(("debug_query_string", mask_statement(pstr(pev("debug_query_string"), 4096))))
    except Exception as e:
        try: q.append(("debug_query_string", mask_statement(pstr(gdb.parse_and_eval("(char *)debug_query_string"), 4096))))
        except Exception: q.append(("debug_query_string", "", "absent", str(e)[:120]))

    planstates, stack = {}, []
    try:
        for i, f in frames():
            nm = f.name() or "??"; extra = ""
            for var in ("pstate", "node", "aggstate", "planstate"):
                try:
                    v = f.read_var(var)
                    if v.is_optimized_out: continue
                    planstates.setdefault(int(v), (i, nm)); extra = "%s=0x%x" % (var, int(v)); break
                except Exception: pass
            sal = f.find_sal()
            stack.append({"frame": i, "function": nm, "where": "%s:%s" % (sal.symtab.filename.split("/")[-1] if sal.symtab else "?", sal.line), "planstate": extra})
    except Exception as e:
        env.error("stack walk: %s" % e)

    tree = []
    def walk(ps, depth):
        p = ps.dereference(); tag = str(p["type"]); pl = p["plan"].dereference()
        row = {"depth": depth, "node": "  " * depth + tag[2:].replace("State", ""), "rows": "%.0f" % float(pl["plan_rows"]),
               "cost": "%.2f..%.2f" % (float(pl["startup_cost"]), float(pl["total_cost"])), "node_id": int(pl["plan_node_id"]),
               "on_stack": ("frame #%d %s" % planstates[int(ps)]) if int(ps) in planstates else ""}
        try: row["progress"] = node_detail(ps, tag)
        except Exception as e: row["progress"] = "<%s>" % str(e)[:80]
        ins = p["instrument"]
        if int(ins): row["progress"] += "; instrumented ntuples=%.0f nloops=%.0f" % (float(ins["ntuples"]), float(ins["nloops"]))
        tree.append(row)
        if depth < 64:
            for c in children(ps, tag): walk(c, depth + 1)
    try:
        ap = pev("ActivePortal")
        if int(ap) == 0:
            q.append(("portal", "none (not executing a query)"))
        else:
            a = ap.dereference()
            q.append(("portal", "'%s' status %s created %s" % (pstr(a["name"]), str(a["status"]), ts_text(a["creation_time"]))))
            q.append(("source text", mask_statement((pstr(a["sourceText"], 4000) or "")[:2000])))
            qd = a["queryDesc"]
            if int(qd):
                qq = qd.dereference(); es = qq["estate"].dereference()
                q.append(("operation / queryId", "%s / %d" % (str(qq["operation"]), int(qq["plannedstmt"]["queryId"]))))
                q.append(("rows produced so far", int(es["es_processed"])))
                pr = qq["params"]
                if int(pr):
                    for k in range(int(pr["numParams"])):
                        q.append(("bind $%d" % (k + 1), "type oid %d isnull=%d datum=0x%x" % (int(pr["params"][k]["ptype"]), int(pr["params"][k]["isnull"]), int(pr["params"][k]["value"]))))
                walk(qq["planstate"], 0)
    except Exception as e:
        env.error("portal: %s" % e)
    env.section_kv("This process: statement", q)
    if tree:
        env.section_table("This process: plan (executing node marked)", [("node", "Node"), ("rows", "Plan rows"), ("cost", "Cost"),
                          ("on_stack", "On the stack"), ("progress", "Progress")], tree)
    env.section_table("This process: stack", [("frame", "#"), ("function", "Function"), ("where", "Where"), ("planstate", "Plan state")], stack)

    tx = []
    try:
        s = pev("CurrentTransactionState").dereference()
        tx.append(("transaction", "state %s, block %s, nesting %d, xid %d" % (str(s["state"]), str(s["blockState"]), int(s["nestingLevel"]), int(s["fullTransactionId"]["value"]) & 0xffffffff)))
    except Exception as e: tx.append(("transaction", "", "absent", str(e)[:120]))
    try:
        a = pev("ActiveSnapshot")
        if int(a) == 0: tx.append(("active snapshot", "none"))
        else:
            sn = a["as_snap"].dereference()
            tx.append(("active snapshot", "xmin %d xmax %d xip %s" % (int(sn["xmin"]), int(sn["xmax"]), [int(sn["xip"][k]) for k in range(min(int(sn["xcnt"]), 20))])))
    except Exception as e: tx.append(("active snapshot", "", "absent", str(e)[:120]))
    env.section_kv("This process: transaction and snapshot", tx)

    try:
        top = pev("TopMemoryContext"); cur = int(pev("CurrentMemoryContext"))
        nodes = []
        def mwalk(c, depth):
            idx = len(nodes); m = c.dereference()
            nodes.append([depth, pstr(m["name"]) or "?", (pstr(m["ident"], 80) or "").replace("\n", " "), int(m["mem_allocated"]), 0, int(c), str(m["type"])])
            tot = 0; ch = m["firstchild"]; n = 0
            while int(ch) and n < 100000:
                tot += mwalk(ch, depth + 1); ch = ch.dereference()["nextchild"]; n += 1
            nodes[idx][4] = tot + nodes[idx][3]
            return nodes[idx][4]
        total = mwalk(top, 0)
        mrows = []
        for d, name, ident_, selfb, sub, addr, typ in nodes:
            if d <= 1 or sub >= 1048576 or addr == cur:
                mrows.append({"context": "  " * d + name, "self_bytes": selfb, "total_bytes": sub, "ident": ident_[:80], "current": addr == cur})
        env.section_table("This process: memory contexts (%d, %.1f MB)" % (len(nodes), total / 1048576.0),
                          [("context", "Context"), ("self_bytes", "Own bytes"), ("total_bytes", "With children"), ("ident", "Ident"), ("current", "Current")], mrows)
        env.fact("pg_memory", {"contexts": len(nodes), "total_bytes": total,
                               "largest": [{"name": n[1], "bytes": n[3]} for n in sorted(nodes, key=lambda n: -n[3])[:5]]})
    except Exception as e:
        env.error("memory contexts: %s" % e)

    err = []
    try:
        depth = evi("errordata_stack_depth", -1)
        err.append(("errordata_stack_depth", "%d%s" % (depth, " (no error being raised)" if depth < 0 else "")))
        for k in range(depth + 1):
            e = pev("errordata")[k]
            err.append(("error [%d]" % k, "elevel %d sqlstate %d at %s:%d %s: %s" % (int(e["elevel"]), int(e["sqlerrcode"]), pstr(e["filename"]), int(e["lineno"]), pstr(e["funcname"]), mask_statement(pstr(e["message"]) or ""))))
    except Exception as e: err.append(("errordata", "", "absent", str(e)[:120]))
    env.section_kv("This process: error stack", err)

    try:
        rows, how = guc_rows()
        sess = [r for r in rows if r["source"] in ("session", "client", "database", "user", "database_user", "interactive", "test")]
        env.section_table("This process: session settings", [("name", "Name"), ("setting", "Value"), ("unit", "Unit"), ("source", "Source")], sess)
    except Exception as e:
        env.error("session settings: %s" % e)

    held = []
    try:
        for k in range(evi("num_held_lwlocks", 0)):
            h = pev("held_lwlocks")[k]
            tn = tranche_name(int(h["lock"]["tranche"]))
            held.append({"tranche": tn, "mode": str(h["mode"]), "lock": "0x%x" % int(h["lock"])})
        if held: env.fact("pg_held_lwlocks", [h["tranche"] for h in held])
        env.section_table("This process: LWLocks held", [("tranche", "LWLock"), ("mode", "Mode"), ("lock", "Address")], held)
    except Exception as e:
        env.error("held_lwlocks: %s" % e)

    try:
        libs = [l.split()[-1] for l in gdb.execute("info sharedlibrary", to_string=True).splitlines() if "pgsql" in l or "postgres" in l.lower()]
        if libs: env.text("This process: loaded server libraries", "\n".join(libs))
    except Exception:
        pass
    try:
        t = ts_unix(pev("stmtStartTimestamp"))
        if t: env.time("lower", t, "this process: statement start")
    except Exception:
        pass
    env.note("formatted_log_time in a backend is inherited from the postmaster at fork: it is not this process's time.")


if __name__ == "__main__":
    pg_run(RID, body, instance=False, need_types=False)
