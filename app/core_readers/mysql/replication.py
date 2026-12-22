# mysql.replication -- replication out of a mysqld core: GTID state (executed, purged, only in the
# table, logged; each set decoded with ITS OWN tsid/sid map: the relay log's retrieved set uses the
# Relay_log_info's private map, and decoding it with the global map prints the wrong UUID), GTIDs
# owned by sessions, every channel (source host/port/user, I/O and SQL thread state, read / relay /
# executed positions, retrieved set, last errors, lag against the best "now"), every applier worker
# with the GTID it applies and what it waits for: a row lock held by a local session ("row lock" edge
# to that session) or the commit order ("commit order" edge to the worker ahead, inferred from the
# GTID order). Dump threads on a source. Master_info::password is in the core in clear: it is never
# shown, only its presence and length.
# Ported from coredump-lab-2026-12-19/mysql/scripts/06-replication.py (run and matched on PS 8.4.13).
# Run: gdb -q -batch -nx -ex 'set pagination off' -x replication.py /usr/sbin/mysqld core.PID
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

RID = "mysql.replication"
RUN = {0: "NOT RUNNING", 1: "RUNNING, NOT CONNECTED", 2: "RUNNING, CONNECTED"}
_TAG = re.compile(r"^[A-Za-z_][A-Za-z0-9_]{0,31}$")


# ---- pure (unit-tested) ----
def valid_tag(s):
    return bool(s) and bool(_TAG.match(s))


def format_gtid_set(intervals, names):
    """intervals: {sidno: [(start, end_exclusive), ...]}; names: {sidno: 'uuid' or 'uuid:tag'}
    -> the text MySQL prints (sorted by uuid, closed ranges)"""
    parts = []
    for sidno, ivs in intervals.items():
        rng = []
        for a, b in sorted(ivs):
            b -= 1
            rng.append("%d" % a if a == b else "%d-%d" % (a, b))
        if rng:
            parts.append((names.get(sidno, "sidno%d" % sidno), ":".join(rng)))
    parts.sort()
    return ",".join("%s:%s" % p for p in parts)


def fmt_gtid(sidno, gno, names):
    if sidno is None or sidno <= 0 or not gno:
        return None
    return "%s:%s" % (names.get(sidno, "sidno%d" % sidno), gno)


def commit_order_targets(workers):
    """workers: [{"id", "gtid": (sidno, gno) or None, "co_wait": bool, "busy": bool}] ->
    {waiting worker id: worker id it waits for}. A worker waiting for commit order waits for the
    transactions before its own; the nearest one in flight is taken (by GTID order: inferred). With no
    GTIDs, the one in-flight worker that is not itself waiting for commit order."""
    out = {}
    inflight = [w for w in workers if w.get("gtid")]
    for w in workers:
        if not w.get("co_wait"):
            continue
        best = None
        if w.get("gtid"):
            s, g = w["gtid"]
            for o in inflight:
                if o["id"] != w["id"] and o["gtid"][0] == s and o["gtid"][1] < g:
                    if best is None or o["gtid"][1] > best["gtid"][1]:
                        best = o
        if best is None:
            cands = [o for o in workers if o["id"] != w["id"] and not o.get("co_wait") and o.get("busy")]
            if len(cands) == 1:
                best = cands[0]
        if best is not None:
            out[w["id"]] = best["id"]
    return out


# ---- reading ----
def fmt_tsid(p):
    s = muuid(mrd(p, 16))
    for get in (lambda: mstdstr(p + 16), lambda: mcstr_at(p + 16, 33)):
        try:
            tag = get()
            if valid_tag(tag):
                return s + ":" + tag
        except Exception:
            pass
    return s


def sidno_names(mp):
    """sidno -> 'uuid[:tag]' of a Tsid_map (8.3+) or Sid_map (pointer or object)"""
    m = mp.dereference() if mp.type.strip_typedefs().code == gdb.TYPE_CODE_PTR else mp
    out = {}
    for fname in ("_sidno_to_tsid", "_sidno_to_sid"):
        try:
            v = m[fname]
        except Exception:
            continue
        try:
            s, n, _et = mvec(v)
            for i in range(n):
                out[i + 1] = fmt_tsid(mu64(s + 8 * i))
        except Exception:
            base, n = mprealloc(v, v.type.strip_typedefs().template_argument(0))
            for i in range(n):
                out[i + 1] = muuid(mrd(int(base[i]["sid"].address), 16))
        return out
    raise gdb.error("no _sidno_to_tsid / _sidno_to_sid in %s" % m.type)


_GLOBAL = {}


def global_names():
    if "n" not in _GLOBAL:
        _GLOBAL["n"] = {}
        for sym in ("global_tsid_map", "global_sid_map"):
            try:
                _GLOBAL["n"] = sidno_names(mev(sym)); break
            except Exception:
                pass
    return _GLOBAL["n"]


def gtid_set(gs):
    """Gtid_set (object or pointer) -> text, decoded with the set's own map"""
    if gs.type.strip_typedefs().code == gdb.TYPE_CODE_PTR:
        gs = gs.dereference()
    names = None
    for f in ("tsid_map", "sid_map"):
        try:
            mp = gs[f]
            if mint(mp):
                names = sidno_names(mp)
            break
        except Exception:
            pass
    if names is None:
        names = global_names()
    IVp = gdb.lookup_type("Gtid_set::Interval").pointer()
    base, n = mprealloc(gs["m_intervals"], IVp)
    ivs = {}
    for i in range(n):
        iv = base[i]; k = 0
        while mint(iv) and k < 100000:
            ivs.setdefault(i + 1, []).append((mint(iv["start"]), mint(iv["end"]))); iv = iv["next"]; k += 1
    return format_gtid_set(ivs, names) or "(empty)"


def owned(thd):
    g = fld(thd, "owned_gtid")
    return fmt_gtid(mint(g["sidno"]), mint(g["gno"]), global_names()), (mint(g["sidno"]), mint(g["gno"]))


def errtxt(o):
    try:
        e = fld(o, "m_last_error")
        n = mint(e["number"])
        return "%s %s (at %s)" % (n, cstr(e["message"], 400), cstr(e["timestamp"], 40)) if n else "none"
    except Exception as ex:
        return "? (%s)" % merr(ex, 60)


def run(env):
    if not mcheck(env):
        return
    thds = mthds(env)
    trx_by_thd = {}
    waits = []
    try:
        for t in mutlist(fld(mev("trx_sys"), "mysql_trx_list"), "mysql_trx_list"):
            th = mint(fld(t, "mysql_thd"))
            if th:
                trx_by_thd[th] = t
            try:
                w = mns(mraw64(fld(t, "lock")["wait_started"])) if mint(matom(fld(t, "lock")["wait_lock"])) else None
                if w:
                    waits.append(w)
            except Exception:
                pass
    except Exception as ex:
        env.note("InnoDB transactions not read (worker lock waits unknown): %s" % merr(ex, 100))
    now = mnow(env, thds, extra=[(max(waits), "newest row-lock wait start (trx->lock.wait_started)")] if waits else [])

    # GTID state
    items = []
    try:
        gst = mev("gtid_state")
        for label, f in (("gtid_executed", "executed_gtids"), ("gtid_purged", "lost_gtids"),
                         ("Only in mysql.gtid_executed", "gtids_only_in_table"), ("previous_gtids_logged", "previous_gtids_logged")):
            try:
                items.append(mkv(label, gtid_set(gst[f])))
            except Exception as ex:
                items.append(mabsent(label, merr(ex, 80)))
    except Exception as ex:
        items.append(mabsent("GTID state", merr(ex, 80)))
    orows = []
    for t in thds:
        try:
            txt, _g = owned(t)
            if txt:
                s = msess(t)
                orows.append({"session": "conn %s" % s["id"], "gtid": txt, "state": s["state"]})
        except Exception:
            break
    env.section_kv("GTID state", items)
    env.section_table("GTIDs owned by sessions (assigned, not committed)", mcols("session:Session", "gtid:GTID", "state:State"), orows)
    env.field("gtid_sets", "read", "each Gtid_set decoded with its own tsid/sid map")

    # dump threads (source side)
    drows = []
    for t in thds:
        s = msess(t)
        if s["command"] not in ("Binlog Dump", "Binlog Dump GTID"):
            continue
        r = {"session": "conn %s" % s["id"], "account": maccount(s), "state": s["state"], "since": miso(s["start"])}
        try: r["replica_server_id"] = mint(fld(t, "server_id"))
        except Exception: pass
        try:
            li = fld(t, "current_linfo")
            if mint(li):
                r["sending"] = "%s:%s" % (cstr(fld(li, "log_file_name"), 300), mint(fld(li, "pos")))
        except Exception: pass
        drows.append(r)
    env.section_table("Dump threads (replicas connected to this server)", mcols("session:Session", "account:Account",
                                                                              "replica_server_id:Replica server id", "sending:Sent up to",
                                                                              "state:State", "since:Since"), drows)
    if not drows:
        env.note("no dump thread in the core (the lab saw one in the live processlist that its core did not have; unexplained)")

    # channels
    mis = []
    try:
        arr = mev("channel_map")["rpl_pfs_mi"]
        lo, hi = arr.type.strip_typedefs().range()
        for i in range(hi - lo + 1):
            if mint(arr[i]):
                mis.append(arr[i])
    except Exception as ex:
        env.error("channel_map.rpl_pfs_mi: %s" % merr(ex))
    crows, wrows = [], []
    for mi in mis:
        it = []
        def g(label, fn, state="read", why=None):
            try:
                it.append(mkv(label, fn(), state, why))
            except Exception as ex:
                it.append(mabsent(label, merr(ex, 80)))
        ch = cstr(fld(mi, "channel"), 64)
        g("Channel", lambda: repr(ch))
        host = cstr(fld(mi, "host"), 255)
        if not host or host == "?":
            it.append(mkv("Configured", "no (an empty default channel)"))
            crows.append(it); continue
        g("Source", lambda: "%s:%s" % (host, mint(fld(mi, "port"))))
        g("Source user", lambda: cstr(fld(mi, "user"), 96))
        try:
            pw = cstr(fld(mi, "password"), 64)
            it.append(mkv("Password", mask("password", pw) if pw else "(empty)", "read",
                          "the core holds Master_info::password in clear; never shown"))
        except Exception as ex:
            it.append(mabsent("Password", merr(ex, 60)))
        g("Source uuid / server id", lambda: "%s / %s" % (cstr(fld(mi, "master_uuid"), 40), mint(fld(mi, "master_id"))))
        g("I/O thread", lambda: RUN.get(mint(matom(fld(mi, "slave_running"))), mint(matom(fld(mi, "slave_running")))))
        io = fld(mi, "info_thd")
        if mint(io):
            s = msess(io); g("I/O thread session", lambda: "conn %s: %s" % (s["id"], s["state"]))
        g("Read from source", lambda: "%s:%s" % (cstr(fld(mi, "master_log_name"), 300), mint(fld(mi, "master_log_pos"))))
        g("Auto position / SSL / retry (s)", lambda: "%s / %s / %s" % (mint(fld(mi, "auto_position")), mint(fld(mi, "ssl")), mint(fld(mi, "connect_retry"))))
        g("Heartbeat period (s) / received", lambda: "%s / %s" % (float(fld(mi, "heartbeat_period")), mint(fld(mi, "received_heartbeats"))))
        it.append(mabsent("Last heartbeat", "Master_info::last_heartbeat is a steady-clock time point, not wall time"))
        g("I/O last error", lambda: errtxt(mi))
        try:
            rli = fld(mi, "rli")
        except Exception as ex:
            it.append(mabsent("Applier", merr(ex))); crows.append(it); continue
        g("SQL thread running", lambda: mint(matom(fld(rli, "slave_running"))))
        co = fld(rli, "info_thd")
        cs = msess(co) if mint(co) else None
        if cs:
            g("Coordinator session", lambda: "conn %s: %s" % (cs["id"], cs["state"]))
        g("Relay log read", lambda: "%s:%s" % (cstr(fld(rli, "event_relay_log_name"), 300), mint(fld(rli, "event_relay_log_pos"))))
        g("Relay log executed", lambda: "%s:%s" % (cstr(fld(rli, "group_relay_log_name"), 300), mint(fld(rli, "group_relay_log_pos"))))
        g("Executed source position", lambda: "%s:%s" % (cstr(fld(rli, "group_master_log_name"), 300), mint(fld(rli, "group_master_log_pos"))))
        g("Retrieved GTID set", lambda: gtid_set(fld(rli, "gtid_set")))
        g("SQL last error", lambda: errtxt(rli))
        g("SQL delay (s)", lambda: mint(fld(rli, "sql_delay")))
        try:
            lmt = mint(fld(rli, "last_master_timestamp"))
            cd = 0
            try: cd = mint(fld(mi, "clock_diff_with_master")) or 0
            except Exception: pass
            if lmt:
                it.append(mkv("Last applied event's source time", miso(lmt)))
                if now:
                    lag = int(now - lmt - cd)
                    it.append(mkv("Lag (Seconds_Behind_Source)", ">= %d" % lag, "inferred",
                                  "newest wall-clock time in the core minus last_master_timestamp minus clock difference"))
                    env.fact("replication_lag_s", lag)
            else:
                it.append(mkv("Lag", "0 or idle (last_master_timestamp = 0)", "inferred", "no event in progress"))
        except Exception as ex:
            it.append(mabsent("Lag", merr(ex, 80)))
        crows.append(it)

        # workers
        try:
            base, n = mprealloc(fld(rli, "workers"), gdb.lookup_type("Slave_worker").pointer())
        except Exception as ex:
            env.error("workers of channel %r: %s" % (ch, merr(ex))); n = 0
        ws = []
        for i in range(n):
            w = base[i]
            if not mint(w):
                continue
            wt = fld(w, "info_thd")
            d = {"id": mint(fld(w, "id")), "w": w, "thd": wt if mint(wt) else None, "gtid": None, "co_wait": False, "busy": False}
            d["sess"] = msess(wt) if d["thd"] is not None else None
            if d["thd"] is not None:
                try:
                    txt, g2 = owned(wt)
                    d["gtid_txt"] = txt
                    if txt:
                        d["gtid"] = g2; d["busy"] = True
                except Exception:
                    d["gtid_txt"] = None
                try:
                    wf = fld(fld(wt, "mdl_context").address, "m_waiting_for")
                    if mint(wf) and "Commit_order" in mvtable(int(wf)):
                        d["co_wait"] = True
                except Exception:
                    pass
                if not d["co_wait"] and "preceding transaction" in (d["sess"]["state"] or ""):
                    d["co_wait"] = True; d["co_how"] = "inferred from the state text"
            ws.append(d)
        targets = commit_order_targets(ws)
        byid = dict((d["id"], d) for d in ws)
        for d in ws:
            s = d["sess"]
            row = {"channel": ch, "worker": d["id"], "session": ("conn %s" % s["id"]) if s else "none",
                   "gtid": d.get("gtid_txt") or "", "state": s["state"] if s else "", "waits_for": ""}
            try:
                row["status"] = str(matom(fld(d["w"], "running_status"))).split("::")[-1]
            except Exception:
                row["status"] = ""
            if s is not None:
                nid = msession_node(env, s)
                env.node(nid, "session", "conn %s" % s["id"], sub="replica worker %s%s" % (d["id"], (" applying " + d["gtid_txt"]) if d.get("gtid_txt") else ""))
                t = trx_by_thd.get(int(d["thd"]))
                if t is not None:
                    tl = fld(t, "lock")
                    wl = mint(matom(tl["wait_lock"]))
                    if wl:
                        bt = matom(tl["blocking_trx"])
                        ws_ = mns(mraw64(tl["wait_started"]))
                        try:
                            LTp = gdb.lookup_type("ib_lock_t").pointer()
                        except Exception:
                            LTp = gdb.lookup_type("lock_t").pointer()
                        lk = gdb.Value(wl).cast(LTp)
                        try:
                            idx = fld(lk, "index")
                            what = "row lock on %s.%s" % (cstr(fld(fld(idx, "table"), "name")["m_name"], 100), cstr(fld(idx, "name")["m_name"], 64))
                        except Exception:
                            what = "a lock"
                        if mint(bt):
                            bthd = fld(bt, "mysql_thd")
                            if mint(bthd):
                                bs = msess(bthd); to = msession_node(env, bs); bl = "conn %s" % bs["id"]
                            else:
                                bid = mint(fld(bt, "id")); to = "trx:%s" % bid; bl = "trx %s (no session)" % bid
                                env.node(to, "trx", "trx %s" % bid, sub="no session")
                            env.edge(nid, to, "row lock", object="replica worker %s applying %s waits for %s held by %s" % (d["id"], d.get("gtid_txt") or "?", what, bl),
                                     since_s=msince(now, ws_), evidence=RID)
                            row["waits_for"] = "%s held by %s, since %s" % (what, bl, miso(ws_))
                if d["co_wait"]:
                    tg = byid.get(targets.get(d["id"]))
                    if tg is not None and tg["sess"] is not None:
                        env.edge(nid, msession_node(env, tg["sess"]), "commit order",
                                 object="replica commit order: worker %s (%s) waits for worker %s (%s) to commit first (inferred from GTID order)" % (
                                     d["id"], d.get("gtid_txt") or "?", tg["id"], tg.get("gtid_txt") or "?"),
                                 since_s=msince(now, s["start"]), evidence=RID)
                        row["waits_for"] = "commit order: worker %s (inferred)" % tg["id"]
                    else:
                        row["waits_for"] = "commit order: the worker ahead is not known"
            wrows.append(row)
        if cs and ("Waiting for replica workers" in cs["state"] or "Waiting for Replica Workers" in cs["state"]):
            cn = msession_node(env, cs)
            for d in ws:
                if d["sess"] is not None and d["busy"]:
                    env.edge(cn, msession_node(env, d["sess"]), "replication",
                             object="coordinator waits for workers to process their queues (inferred: busy workers)",
                             since_s=msince(now, cs["start"]), evidence=RID)
    for it in crows:
        env.section_kv("Channel %s" % (it[0]["value"] if it else "?"), it)
    if not mis:
        env.section_kv("Channels", [mkv("Replica channels", "none configured")])
    env.section_table("Applier workers", mcols("channel:Channel", "worker:Worker", "session:Session", "gtid:Applying GTID",
                                               "status:Status", "state:State", "waits_for:Waits for"), wrows)
    env.field("commit_order_target", "inferred", "a worker waiting for commit order is linked to the nearest in-flight "
              "worker before it by GTID; the commit-order queue itself is not read")
    env.field("semisync", "absent", "semi-synchronous replication state is not read by this reader")


def main():
    env = Env(RID)
    msetup()
    try:
        run(env)
    except Exception as ex:
        env.error("mysql.replication: %s" % merr(ex))
    emit(env)


if __name__ == "__main__":
    main()
