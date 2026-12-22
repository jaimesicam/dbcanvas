# mysql.binlog -- the binary log out of a mysqld core: current file and end position, prepared XIDs
# that hold a rotation, bytes written, and (best effort) the group-commit stages: the sessions
# queued for the flush / sync / commit stages, and the leader of each stage, taken as the owner of
# the stage's mutex (LOCK_log, LOCK_sync, LOCK_commit: pthread __owner = LWP -> session).
# The stage manager is a function-local static (Commit_stage_manager::get_instance()::shared_instance)
# that gdb did not find by name in the lab (PS 8.4.13): this reader also tries the mangled name in the
# ELF symbol table. If neither works, the queues are "absent" with the reason.
# Ported from coredump-lab-2026-12-19/mysql/scripts/06-replication.py (binlog part).
# Run: gdb -q -batch -nx -ex 'set pagination off' -x binlog.py /usr/sbin/mysqld core.PID
# @@LIB@@
# ---- mysql common begin ----
import json, re, struct, sys, time
try:
    import gdb
except ImportError:          # unit tests import the pure parts without gdb
    gdb = None


def msetup():
    for c in ("set print pretty off", "set print object off", "set pagination off", "set width 0",
              "set max-value-size unlimited", "set print elements 4096"):
        try:
            gdb.execute(c, to_string=True)
        except Exception:
            pass


def mev(e):
    return gdb.parse_and_eval(e)


def mrd(a, n):
    return bytes(gdb.selected_inferior().read_memory(a, n))


def mu8(a): return mrd(a, 1)[0]
def mu16(a): return struct.unpack("<H", mrd(a, 2))[0]
def mu32(a): return struct.unpack("<I", mrd(a, 4))[0]
def mi32(a): return struct.unpack("<i", mrd(a, 4))[0]
def mu64(a): return struct.unpack("<Q", mrd(a, 8))[0]
def mi64(a): return struct.unpack("<q", mrd(a, 8))[0]
def mf64(a): return struct.unpack("<d", mrd(a, 8))[0]


def mint(v):
    try:
        return int(v)
    except Exception:
        return None


def matom(v):
    """std::atomic<T> -> T (integral: _M_i, pointer: _M_b._M_p); anything else as is"""
    try:
        return v["_M_i"]
    except Exception:
        pass
    try:
        return v["_M_b"]["_M_p"]
    except Exception:
        return v


def mraw64(v):
    """an 8-byte value read raw at v's address (std::chrono time points, atomics of them)"""
    try:
        return mi64(int(v.address))
    except Exception:
        return mint(v)


def mlex(v, maxlen=1 << 16):
    """LEX_CSTRING / LEX_STRING {str, length}"""
    try:
        p = mint(v["str"]); n = mint(v["length"]) or 0
        if not p or n <= 0:
            return ""
        return mrd(p, min(n, maxlen)).decode("utf-8", "replace")
    except Exception:
        return ""


def msql(v, maxlen=1 << 16):
    """sql String {m_ptr, m_length}"""
    try:
        p = mint(v["m_ptr"]); n = mint(v["m_length"]) or 0
        if not p or n <= 0:
            return ""
        return mrd(p, min(n, maxlen)).decode("utf-8", "replace")
    except Exception:
        return ""


def mcstr_at(a, maxlen=512):
    if not a:
        return ""
    out = b""
    try:
        while len(out) < maxlen:
            b = mrd(a + len(out), 64)
            i = b.find(b"\x00")
            if i >= 0:
                out += b[:i]
                break
            out += b
    except Exception:
        pass
    return out[:maxlen].decode("utf-8", "replace")


def mstdstr(a):
    """libstdc++ std::string at address a"""
    p = mu64(a); n = mu64(a + 8)
    if not p or n > (1 << 20):
        return ""
    return mrd(p, n).decode("utf-8", "replace")


def mlist(first, nextname, limit=100000):
    """intrusive singly linked list: first is a T*, the next pointer is field nextname"""
    cur = first; n = 0
    while mint(cur) and n < limit:
        yield cur
        cur = fld(cur, nextname); n += 1


def mutlist(base, nodename, limit=200000):
    """InnoDB UT_LIST: base.first_element, node->NODENAME.next"""
    cur = base["first_element"]; n = 0
    while mint(cur) and n < limit:
        yield cur
        cur = fld(cur, nodename)["next"]; n += 1


def mumap(m, limit=1000000):
    """libstdc++ std::unordered_map: node addresses; node = {next*, value...}, value at node+8"""
    h = m["_M_h"]
    n = mint(h["_M_before_begin"]["_M_nxt"]); i = 0
    while n and i < limit:
        yield n
        n = mu64(n); i += 1


def mvec(v):
    """std::vector<T> -> (start address, count, element type)"""
    s = v["_M_impl"]["_M_start"]; e = v["_M_impl"]["_M_finish"]
    et = s.type.strip_typedefs().target()
    return int(s), ((int(e) - int(s)) // et.sizeof if et.sizeof else 0), et


def mprealloc(arr, elemtype):
    """Prealloced_array<T, N> -> (gdb pointer to the first element, count)"""
    isz = mint(arr["m_inline_size"])
    if isz is not None and isz >= 0:
        return arr["m_buff"].address.cast(elemtype.pointer()), isz
    return arr["m_ext"]["m_array_ptr"], mint(arr["m_ext"]["m_alloced_size"]) or 0


def menum(tname, v):
    """name of enumerator v of enum tname (or the number)"""
    try:
        return str(gdb.Value(int(v)).cast(gdb.lookup_type(tname))).split("::")[-1]
    except Exception:
        return str(mint(v))


def mvtable(addr):
    """the dynamic class of the polymorphic object at addr, from its vtable symbol"""
    try:
        s = gdb.execute("info symbol 0x%x" % mu64(addr), to_string=True)
        m = re.search(r"vtable for (\S+)", s)
        return m.group(1) if m else ""
    except Exception:
        return ""


def _moff1(t, name):
    t = t.strip_typedefs()
    for f in t.fields():
        if f.name == name and not f.is_base_class:
            return f.bitpos // 8, f.type
    for f in t.fields():
        if f.is_base_class or (not f.name and f.type.strip_typedefs().code in (gdb.TYPE_CODE_STRUCT, gdb.TYPE_CODE_UNION)):
            r = _moff1(f.type, name)
            if r:
                return f.bitpos // 8 + r[0], r[1]
    return None


def moff(t, path):
    """(offset, gdb.Type) of a dotted member path inside type t, for raw reads of whole arrays"""
    if isinstance(t, str):
        t = gdb.lookup_type(t)
    off = 0
    for name in path.split("."):
        r = _moff1(t, name)
        if r is None:
            raise gdb.error("no member %s in %s" % (name, t))
        off += r[0]; t = r[1]
    return off, t


def mvar_int(name, size=8, signed=False):
    """(value, how) of an integral or pointer global. An 'optimized out' variable does not raise in
    gdb, its int() does: then the address comes from the ELF symbol table (sym_addr) and the value
    is read raw. -> (None, why) when neither works."""
    why = None
    try:
        v = mev(name)
        if not v.is_optimized_out:
            x = mint(matom(v))
            if x is not None:
                return x, "read"
        why = "optimized out"
    except Exception as ex:
        why = merr(ex, 80)
    try:
        a = sym_addr(name)
    except Exception:
        a = None
    if a:
        try:
            f = {1: "b", 2: "h", 4: "i", 8: "q"}[size]
            return struct.unpack("<" + (f if signed else f.upper()), mrd(a, size))[0], "ELF symbol table (debug info: %s)" % why
        except Exception as ex:
            return None, "symbol at 0x%x not readable: %s" % (a, merr(ex, 60))
    return None, why


def merr(ex, n=160):
    return str(ex).strip().splitlines()[0][:n] if str(ex).strip() else type(ex).__name__


# ---- pure helpers (no gdb) ----
def miso(sec):
    """seconds since the epoch (float) -> RFC 3339 UTC with milliseconds"""
    if sec is None:
        return None
    try:
        ms = int(round(sec * 1000))
        return time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(ms // 1000)) + ".%03dZ" % (ms % 1000)
    except Exception:
        return None


def mns(ns):
    """a system_clock count: ns in 8.x; a plain time_t on older builds"""
    if not ns:
        return None
    return ns / 1e9 if ns > 1e12 else float(ns)


def msince(now, t):
    if now is None or t is None:
        return None
    return round(max(0.0, now - t), 3)


MYSQL_COMMANDS = {0: "Sleep", 1: "Quit", 2: "Init DB", 3: "Query", 4: "Field List", 5: "Create DB", 6: "Drop DB",
            7: "Refresh", 8: "Shutdown", 9: "Statistics", 10: "Processlist", 11: "Connect", 12: "Kill",
            13: "Debug", 14: "Ping", 15: "Time", 16: "Delayed insert", 17: "Change user", 18: "Binlog Dump",
            19: "Table Dump", 20: "Connect Out", 21: "Register Replica", 22: "Prepare", 23: "Execute",
            24: "Long Data", 25: "Close stmt", 26: "Reset stmt", 27: "Set option", 28: "Fetch", 29: "Daemon",
            30: "Binlog Dump GTID", 31: "Reset Connection", 32: "Clone"}

_M_SQL_SECRET = re.compile(
    r"((?:IDENTIFIED\s+(?:WITH\s+\S+\s+)?(?:BY|AS)|\bPASSWORD\s*\(|\b(?:SOURCE|MASTER)_PASSWORD\s*=?"
    r"|\bSET\s+PASSWORD\b[^=]*=|\bPASSWORD\s*=?|\bAUTH\s+|\bREPLACE\s+)\s*)"
    r"('(?:[^'\\]|\\.|'')*(?:'|$)|\"(?:[^\"\\]|\\.|\"\")*(?:\"|$))", re.I)


def mmask_sql(text):
    """statement text with the literals of IDENTIFIED BY, PASSWORD(...), SOURCE_PASSWORD=, SET PASSWORD,
    ... masked (section 12 of the spec): "******** (set, N bytes[, ref sN])" with _lib inlined, else <secret>.
    Other literals are kept."""
    if not text:
        return text
    mk = globals().get("masked")  # _lib/mask.py when inlined: length and, in a run by the app, a Reveal ref

    def one(m):
        lit = m.group(2)
        if mk is None:
            return m.group(1) + "<secret>"
        if globals().get("dbc_raw") and dbc_raw():
            return m.group(1) + lit
        q = lit[:1]
        inner = lit[1:-1] if len(lit) > 1 and lit.endswith(q) else lit[1:]
        return m.group(1) + mk(inner, "statement: " + m.group(1).strip()[:40])
    return _M_SQL_SECRET.sub(one, text)


def muuid(b):
    h = bytes(b).hex()
    return "%s-%s-%s-%s-%s" % (h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])


def msockaddr(b):
    """sockaddr_storage bytes -> 'ip:port' (None when the family is 0, i.e. not filled in)"""
    fam = struct.unpack_from("<H", b, 0)[0]
    port = struct.unpack_from(">H", b, 2)[0]
    if fam == 2:
        return "%d.%d.%d.%d:%d" % (b[4], b[5], b[6], b[7], port)
    if fam == 10:
        if b[8:20] == b"\x00" * 10 + b"\xff\xff":
            return "%d.%d.%d.%d:%d" % (b[20], b[21], b[22], b[23], port)
        return "[" + ":".join("%x" % struct.unpack_from(">H", b, 8 + 2 * i)[0] for i in range(8)) + "]:%d" % port
    if fam == 1:
        return "unix socket"
    if fam == 0:
        return None
    return "family %d" % fam


def mcol(spec):
    """'key:Label' -> a column dict"""
    k, _, l = spec.partition(":")
    return {"key": k, "label": l or k}


def mcols(*specs):
    return [mcol(s) for s in specs]


def mkv(label, value, state="read", why=None):
    d = {"label": label, "value": value, "state": state}
    if why:
        d["why"] = why
    return d


def mabsent(label, why):
    return mkv(label, None, "absent", why)


# ---- sessions (gdb) ----
M_MAXSESS = 4000


def mthds(env=None):
    """every THD* in Global_THD_manager's partitions"""
    out = []
    try:
        mgr = mev("Global_THD_manager::thd_manager")
        THDpp = gdb.lookup_type("THD").pointer().pointer()
    except Exception as ex:
        if env is not None:
            env.error("session list (Global_THD_manager::thd_manager): %s" % merr(ex))
        return out
    try:
        lo, hi = mgr["thd_list"].type.strip_typedefs().range()      # NUM_PARTITIONS (8): never read past it
        nparts = hi - lo + 1
    except Exception:
        nparts = 8
    for p in range(nparts):
        try:
            arr = mgr["thd_list"][p]
            isz = mint(arr["m_inline_size"])
        except Exception:
            break
        if isz is None:
            continue
        if isz >= 0:
            n = isz; base = arr["m_buff"].address.cast(THDpp)
        else:
            n = mint(arr["m_ext"]["m_alloced_size"]) or 0; base = arr["m_ext"]["m_array_ptr"]
        for i in range(n):
            t = base[i]
            if mint(t):
                out.append(t)
            if len(out) >= M_MAXSESS:
                if env is not None:
                    env.note("more than %d sessions: the rest are not read" % M_MAXSESS)
                return out
    return out


_M_SESS = {}


def msess(thd):
    """the cheap facts of a session, cached: id, account, command, state, query (masked), statement
    start (THD::start_time, wall clock), OS thread id (PFS_thread::m_thread_os_id)"""
    a = int(thd)
    if a in _M_SESS:
        return _M_SESS[a]
    s = {"addr": a, "id": None, "user": "", "host": "", "ip": "", "command": None, "state": "",
         "query": "", "start": None, "lwp": None, "system": False, "db": ""}
    try: s["id"] = mint(fld(thd, "m_thread_id"))
    except Exception: pass
    try:
        sc = fld(thd, "m_security_ctx")
        s["user"] = msql(fld(sc, "m_user")); s["host"] = msql(fld(sc, "m_host")); s["ip"] = msql(fld(sc, "m_ip"))
    except Exception: pass
    try: s["command"] = MYSQL_COMMANDS.get(mint(fld(thd, "m_command")), mint(fld(thd, "m_command")))
    except Exception: pass
    try:
        pi = fld(thd, "m_proc_info")
        s["state"] = cstr(pi, 128) if mint(pi) else ""
    except Exception: pass
    try: s["query"] = mmask_sql(mlex(fld(thd, "m_query_string"), 4096))
    except Exception: pass
    try: s["db"] = mlex(fld(thd, "m_db"), 256)
    except Exception: pass
    try:
        tv = fld(thd, "start_time")
        sec = mint(tv["tv_sec"])
        if sec:
            s["start"] = sec + (mint(tv["tv_usec"]) or 0) / 1e6
    except Exception: pass
    try: s["system"] = "NON_SYSTEM" not in str(fld(thd, "system_thread"))
    except Exception: pass
    try:
        p = matom(fld(thd, "m_psi"))
        if mint(p):
            s["lwp"] = mint(fld(p.cast(gdb.lookup_type("PFS_thread").pointer()), "m_thread_os_id"))
    except Exception: pass
    _M_SESS[a] = s
    return s


def msid(s):
    return "session:%s" % s["id"]


def maccount(s):
    if s["user"]:
        return "%s@%s" % (s["user"], s["host"] or s["ip"] or "?")
    return "system thread" if s["system"] else "unauthenticated"


def msession_node(env, s, now=None):
    """adds the session's graph node (merged by id across readers) and returns its id"""
    nid = msid(s)
    sub = maccount(s)
    if s["command"] is not None:
        sub += ", %s" % s["command"]
    if s["state"]:
        sub += ", %s" % s["state"]
    env.node(nid, "session", "conn %s" % s["id"], sub=sub, lwp=s["lwp"],
             doing=(s["query"][:200] if s["query"] else None))
    return nid


def mnow(env, thds, extra=()):
    """'now' is not stored in a core: the newest wall-clock time found is a lower bound.
    extra: (sec, source) candidates from the reader (wait starts, ...). Adds env.time."""
    best = (None, None)
    for t in thds:
        s = msess(t)
        if s["start"] and (best[0] is None or s["start"] > best[0]):
            best = (s["start"], "newest statement start (THD::start_time, wall clock) of conn %s" % s["id"])
    for sec, src in extra:
        if sec and (best[0] is None or sec > best[0]):
            best = (sec, src)
    if best[0] is not None:
        env.time("lower", miso(best[0]), best[1])
    # A live core written by DBCanvas knows its "now" exactly: wait ages count from it (B2: the
    # ALTER read 5.0 s against the newest statement start, 21.9 s in truth).
    w = writer_at()
    if w and (best[0] is None or w >= best[0]):
        env.time("point", miso(w), "the DBCanvas core writer's wall clock when it stopped the process")
        return w
    return best[0]

def mcheck(env):
    """is this a mysqld with its debug information? else ok:false with the reason"""
    try:
        gdb.lookup_type("THD")
        return True
    except Exception as ex:
        why = merr(ex, 80)
    try:
        a = sym_addr("server_version")
    except Exception:
        a = None
    env.ok = False
    if a:
        env.error("needs the mysqld debug information (debuginfo package of this exact build): %s" % why)
    else:
        env.error("not a mysqld core, or the binary has no symbols: %s" % why)
    return False

class MErrs(object):
    """per-session failures, one error line per kind: 'user variables: <error> (conn 12 and 340 more)'"""
    def __init__(self):
        self.d = {}

    def add(self, kind, who, ex):
        k = (kind, merr(ex, 120))
        if k in self.d:
            self.d[k][1] += 1
        else:
            self.d[k] = [who, 0]

    def flush(self, env):
        for (kind, msg), (who, more) in self.d.items():
            env.error("%s: %s (%s%s)" % (kind, msg, who, " and %d more" % more if more else ""))
# ---- mysql common end ----

RID = "mysql.binlog"
STAGES = ["BINLOG_FLUSH", "SYNC", "COMMIT", "AFTER_COMMIT", "COMMIT_ORDER_FLUSH"]
STAGE_LOCK = {"BINLOG_FLUSH": "LOCK_log", "SYNC": "LOCK_sync", "COMMIT": "LOCK_commit"}
CSM_MANGLED = "_ZZN20Commit_stage_manager12get_instanceEvE15shared_instance"


# ---- pure (unit-tested) ----
def follower_leader(owners):
    """owners: {stage: session id or None} for BINLOG_FLUSH/SYNC/COMMIT -> (stage, session) a fetched
    follower most likely waits on: the furthest stage whose lock is held (inferred)"""
    for st in ("COMMIT", "SYNC", "BINLOG_FLUSH"):
        if owners.get(st):
            return st, owners[st]
    return None, None


# ---- reading ----
def mutex_owner(expr):
    """LWP owning a mysql_mutex_t (glibc pthread_mutex_t __data.__owner), 0 if free"""
    v = mev(expr)
    try:
        return mint(v["m_mutex"]["m_u"]["m_native"]["__data"]["__owner"]), "read"
    except Exception:
        return mi32(int(v.address) + 8), "inferred"      # __owner sits at +8 in glibc's mutex


def stage_manager(env):
    for how, fn in (("mysql_bin_log.stage_manager (8.0.19 and older)", lambda: mev("mysql_bin_log.stage_manager")),
                    ("Commit_stage_manager::get_instance()::shared_instance",
                     lambda: mev("'Commit_stage_manager::get_instance()::shared_instance'")),
                    ("ELF symbol %s" % CSM_MANGLED, lambda: _from_symtab())):
        try:
            v = fn()
            if v is not None:
                return v, how
        except Exception as ex:
            env.note("group commit: %s: %s" % (how, merr(ex, 100)))
    return None, None


def _from_symtab():
    a = sym_addr(CSM_MANGLED)
    if not a:
        raise gdb.error("not in the symbol table")
    return gdb.Value(a).cast(gdb.lookup_type("Commit_stage_manager").pointer()).dereference()


def run(env):
    if not mcheck(env):
        return
    items = []
    try:
        f = cstr(mev("mysql_bin_log.log_file_name"), 512)
        items.append(mkv("File", f or "(binary log off)"))
    except Exception as ex:
        env.ok = False
        env.error("mysql_bin_log: %s" % merr(ex))
        return
    for label, expr in (("End position", "mysql_bin_log.atomic_binlog_end_pos"),
                        ("Prepared XIDs (block rotation)", "mysql_bin_log.m_atomic_prep_xids"),
                        ("Bytes written to this file", "mysql_bin_log.bytes_written")):
        try:
            items.append(mkv(label, mint(matom(mev(expr)))))
        except Exception as ex:
            items.append(mabsent(label, merr(ex)))
    for label, sym in (("sync_binlog", "sync_binlog_period"), ("binlog_group_commit_sync_delay", "opt_binlog_group_commit_sync_delay"),
                       ("binlog_group_commit_sync_no_delay_count", "opt_binlog_group_commit_sync_no_delay_count")):
        v, how = mvar_int(sym, 4)
        items.append(mabsent(label, how) if v is None else mkv(label, v, "read" if how == "read" else "inferred", None if how == "read" else how))
    env.section_kv("Binary log", items)

    thds = mthds(env)
    now = mnow(env, thds)
    by_lwp = {}
    for t in thds:
        s = msess(t)
        if s["lwp"]:
            by_lwp[s["lwp"]] = s
    owners, orows = {}, []
    for st, lk in STAGE_LOCK.items():
        try:
            lwp, state = mutex_owner("mysql_bin_log.%s" % lk)
            s = by_lwp.get(lwp) if lwp else None
            owners[st] = s
            orows.append({"stage": st, "lock": lk, "owner_lwp": lwp or None,
                          "session": ("conn %s" % s["id"]) if s else ("background thread" if lwp else "free"),
                          "how": "pthread __owner (%s)" % state})
        except Exception as ex:
            owners[st] = None
            orows.append({"stage": st, "lock": lk, "owner_lwp": None, "session": "?", "how": merr(ex, 80)})
    env.section_table("Stage locks (the owner is the stage leader)", mcols("stage:Stage", "lock:Mutex", "owner_lwp:Owner LWP",
                                                                          "session:Session", "how:How"), orows)

    csm, how = stage_manager(env)
    qrows = []
    queued = set()
    if csm is None:
        env.field("group_commit_queues", "absent", "Commit_stage_manager instance not found by name nor in the "
                  "ELF symbol table (function-local static); stage owners above are still read")
    else:
        env.field("group_commit_queues", "read", how)
        try:
            q = csm["m_queue"]
            lo, hi = q.type.strip_typedefs().range()
            for i in range(hi + 1):
                name = STAGES[i] if i < len(STAGES) else str(i)
                m = q[i]
                try:
                    size = mint(matom(m["m_size"]))
                except Exception:
                    size = None
                t = m["m_first"]; k = 0
                lead = owners.get(name)
                while mint(t) and k < 10000:
                    s = msess(t); queued.add(s["addr"])
                    qrows.append({"stage": name, "pos": k + 1, "session": "conn %s" % s["id"], "size": size,
                                  "waits_for": ("conn %s (holds %s)" % (lead["id"], STAGE_LOCK.get(name))) if lead else "-"})
                    if lead and lead["addr"] != s["addr"]:
                        env.edge(msession_node(env, s), msession_node(env, lead), "group commit",
                                 object="queued for the binlog %s stage; leader holds %s" % (name, STAGE_LOCK.get(name)),
                                 since_s=msince(now, s["start"]), evidence=RID)
                    elif name in STAGE_LOCK and not lead:
                        oid = "obj:binlog %s stage" % name
                        env.node(oid, "object", "binlog %s stage" % name, sub="no session holds %s" % STAGE_LOCK[name])
                        env.edge(msession_node(env, s), oid, "group commit", object="queued for the binlog %s stage" % name,
                                 since_s=msince(now, s["start"]), evidence=RID)
                    t = fld(t, "next_to_commit"); k += 1
        except Exception as ex:
            env.error("group commit queues: %s" % merr(ex))
    # followers already taken by a leader: THD::tx_commit_pending, not in a queue, not a leader
    leaders = set(s["addr"] for s in owners.values() if s)
    pend = 0
    try:
        for t in thds:
            if int(t) in queued or int(t) in leaders:
                continue
            if mint(fld(t, "tx_commit_pending")):
                pend += 1
                s = msess(t)
                st, lead = follower_leader(dict((k, (v["id"] if v else None)) for k, v in owners.items()))
                ls = owners.get(st) if st else None
                qrows.append({"stage": "taken by a leader", "pos": None, "session": "conn %s" % s["id"], "size": None,
                              "waits_for": ("conn %s (holds %s, inferred)" % (ls["id"], STAGE_LOCK[st])) if ls else "?"})
                if ls:
                    env.edge(msession_node(env, s), msession_node(env, ls), "group commit",
                             object="follower in binlog group commit; leader inferred: holder of %s" % STAGE_LOCK[st],
                             since_s=msince(now, s["start"]), evidence=RID)
        env.field("followers", "read", "THD::tx_commit_pending; which leader a fetched follower waits for is inferred")
    except Exception as ex:
        env.field("followers", "absent", "THD::tx_commit_pending: %s" % merr(ex))
    env.section_table("Group commit queues", mcols("stage:Stage", "pos:#", "session:Session", "size:Queue size",
                                                   "waits_for:Waits for"), qrows)
    env.field("leader_activity", "absent", "what the leader does (fsync of which file) needs its frames and "
              "registers: see any.syscalls / the thread view")


def main():
    env = Env(RID)
    msetup()
    try:
        run(env)
    except Exception as ex:
        env.error("mysql.binlog: %s" % merr(ex))
    emit(env)


if __name__ == "__main__":
    main()
