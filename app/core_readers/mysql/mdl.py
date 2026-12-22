# mysql.mdl -- metadata locks out of a mysqld core: every ticket held (namespace, object, type,
# duration EXPLICIT/TRANSACTION/STATEMENT as the core has it), every pending request, the waiting
# queue of each lock in queue order, and the wait graph: who waits for whom, using the lock
# strategy's own incompatibility bitmaps (a SHARED_READ can wait for a *pending* EXCLUSIVE ahead).
# User-level locks (GET_LOCK) are "user lock" edges, LOCK TABLES / FLUSH TABLES WITH READ LOCK
# holders "table lock" edges. A replica worker waiting for commit order also sits in
# MDL_context::m_waiting_for (a Commit_order_lock_graph): it is listed, NOT drawn as a metadata
# lock (mysql.replication draws the commit-order edge).
# Ported from coredump-lab-2026-12-19/mysql/scripts/01-mdl.py (run and matched on PS 8.4.13).
# Run: gdb -q -batch -nx -ex 'set pagination off' -x mdl.py /usr/sbin/mysqld core.PID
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

RID = "mysql.mdl"
DUR = ["STATEMENT", "TRANSACTION", "EXPLICIT"]


# ---- pure (unit-tested) ----
def mdl_key_split(raw, db_len, name_len=None):
    """MDL_key bytes: namespace byte, db, NUL, name, NUL -> (namespace number, db, name)"""
    ns = raw[0]
    db = bytes(raw[1:1 + db_len]).decode("utf-8", "replace")
    if name_len is not None:
        nm = bytes(raw[2 + db_len:2 + db_len + name_len])
    else:
        nm = bytes(raw[2 + db_len:max(2 + db_len, len(raw) - 1)])
    return ns, db, nm.split(b"\x00", 1)[0].decode("utf-8", "replace")


def mdl_obj_text(ns, db, name):
    if db and name:
        o = "%s.%s" % (db, name)
    else:
        o = name or db
    return ("%s %s" % (ns, o)).strip()


def mdl_type_name(n):
    return n[4:] if isinstance(n, str) and n.startswith("MDL_") else n


def mdl_edge_kind(ns, holder_duration, pending=False):
    """the wait-graph kind of 'waits for a lock in namespace ns held with holder_duration'"""
    if ns in ("USER_LEVEL_LOCK", "LOCKING_SERVICE"):
        return "user lock"
    if pending:
        return "metadata lock"
    if holder_duration == "EXPLICIT" and ns in ("TABLE", "GLOBAL", "COMMIT"):
        return "table lock"      # LOCK TABLES, FLUSH TABLES WITH READ LOCK
    return "metadata lock"


def mdl_blockers(waiter, wtype, granted, waiting, granted_incompat, waiting_incompat):
    """who blocks `waiter` (a context id) wanting lock type number `wtype`:
    granted: [(ctx, type, duration, fast_path)], waiting: [(ctx, type)] in queue order;
    granted_incompat / waiting_incompat: the strategy bitmaps for wtype (bit n = type n conflicts).
    -> [(ctx, "holds"|"pending", type, duration or None)]"""
    out = []
    seen = set()
    for c, t, d, _fast in granted:
        if c != waiter and (granted_incompat >> t) & 1 and (c, "holds", t) not in seen:
            seen.add((c, "holds", t)); out.append((c, "holds", t, d))
    for c, t in waiting:
        if c != waiter and (waiting_incompat >> t) & 1 and (c, "pending", t) not in seen:
            seen.add((c, "pending", t)); out.append((c, "pending", t, None))
    return out


def wait_roots(edges):
    """edges: {waiter: [blocker, ...]} -> {root: number of distinct waiters behind it}"""
    waiters = set(edges)
    blockers = set(b for bl in edges.values() for b in bl)
    rev = {}
    for w, bl in edges.items():
        for b in bl:
            rev.setdefault(b, set()).add(w)
    out = {}
    for r in blockers - waiters:
        seen = set(); stack = [r]
        while stack:
            x = stack.pop()
            for w in rev.get(x, ()):
                if w not in seen:
                    seen.add(w); stack.append(w)
        out[r] = len(seen)
    return out


# ---- reading ----
def read_key(lk):
    kp = fld(lk, "key").address
    ln = mint(fld(kp, "m_length")) or 0
    dl = mint(fld(kp, "m_db_name_length")) or 0
    try:
        nl = mint(fld(kp, "m_object_name_length"))
    except Exception:
        nl = None
    raw = mrd(int(fld(kp, "m_ptr").address), max(ln, 1))
    ns, db, name = mdl_key_split(raw, dl, nl)
    return menum("MDL_key::enum_mdl_namespace", ns), db, name


def tname(t):
    return mdl_type_name(menum("enum_mdl_type", t))


def run(env):
    if not mcheck(env):
        return
    thds = mthds(env)
    if not thds:
        env.ok = False
        env.error("no sessions read: nothing to do")
        return
    try:
        gdb.lookup_type("MDL_ticket")
    except Exception as ex:
        env.ok = False
        env.error("needs debuginfo: %s" % merr(ex))
        return
    now = mnow(env, thds)
    ctx2thd = {}
    for t in thds:
        try:
            ctx2thd[int(fld(t, "mdl_context").address)] = t
        except Exception as ex:
            env.error("THD::mdl_context: %s" % merr(ex)); break
    locks = {}           # MDL_lock address -> {key, granted, waiting, ptr}
    waits = {}           # ctx -> (lock address, type)
    held = []
    other = []           # waits in the MDL graph that are not metadata locks
    how = {"store": None}
    errs = MErrs()

    def L(lk):
        a = int(lk)
        if a not in locks:
            try:
                key = read_key(lk)
            except Exception as ex:
                key = ("?", "", "0x%x (%s)" % (a, merr(ex, 60)))
            locks[a] = {"key": key, "granted": [], "waiting": [], "ptr": lk}
        return locks[a]

    def ctx_lists(ctx):
        try:
            store = fld(ctx, "m_ticket_store")
            how["store"] = how["store"] or "MDL_context::m_ticket_store.m_durations[] (8.0.18+)"
            return [(d, store["m_durations"][d]["m_ticket_list"]["m_first"]) for d in range(3)]
        except Exception:
            tk = fld(ctx, "m_tickets")
            how["store"] = how["store"] or "MDL_context::m_tickets[] (before 8.0.18)"
            return [(d, tk[d]["m_first"]) for d in range(3)]

    for ca, t in ctx2thd.items():
        s = msess(t)
        try:
            ctx = fld(t, "mdl_context").address
            for d, first in ctx_lists(ctx):
                for tk in mlist(first, "next_in_context"):
                    lk = fld(tk, "m_lock"); ty = mint(fld(tk, "m_type"))
                    try:
                        fast = bool(mint(fld(tk, "m_is_fast_path")))
                    except Exception:
                        fast = False
                    l = L(lk)
                    l["granted"].append((ca, ty, DUR[d], fast))
                    held.append({"session": "conn %s" % s["id"], "type": tname(ty), "ns": l["key"][0],
                                 "object": mdl_obj_text("", l["key"][1], l["key"][2]), "duration": DUR[d],
                                 "fast_path": "yes" if fast else ""})
            wf = fld(ctx, "m_waiting_for")
            if mint(wf):
                cls = mvtable(int(wf))
                if not cls:
                    # no vtable symbol: it is a ticket only if the ticket's own context is this one
                    try:
                        tk = wf.cast(gdb.lookup_type("MDL_ticket").pointer())
                        if int(fld(tk, "m_ctx")) == ca:
                            cls = "MDL_ticket"
                            env.note("vtable symbol not resolved: a pending request was taken as an MDL_ticket because its m_ctx matched")
                    except Exception:
                        pass
                if cls == "MDL_ticket" or cls.endswith("::MDL_ticket"):
                    tk = wf.cast(gdb.lookup_type("MDL_ticket").pointer())
                    lk = fld(tk, "m_lock"); ty = mint(fld(tk, "m_type"))
                    L(lk); waits[ca] = (int(lk), ty)
                else:
                    other.append((t, cls or "unknown (vtable not resolved)", wf))
        except Exception as ex:
            errs.add("MDL context", "conn %s" % s["id"], ex)
    errs.flush(env)
    env.field("ticket_store", "read", how["store"])
    env.field("duration", "read", "from the ticket list the ticket is on in the core; performance_schema "
              "shows TRANSACTION for LOCK TABLES tickets, the core has them as EXPLICIT")
    env.field("wait_since", "inferred", "an MDL wait keeps no start time: since_s is the waiter's "
              "statement start (THD::start_time), an upper bound of the wait")

    for a, l in locks.items():
        lk = l["ptr"]
        try:
            for tk in mlist(fld(lk, "m_waiting")["m_list"]["m_first"], "next_in_lock"):
                l["waiting"].append((int(fld(tk, "m_ctx")), mint(fld(tk, "m_type"))))
        except Exception as ex:
            env.error("waiting queue of %s: %s" % (mdl_obj_text(*l["key"]), merr(ex)))

    def who(ca):
        t = ctx2thd.get(ca)
        return ("conn %s" % msess(t)["id"]) if t is not None else "context 0x%x (no session)" % ca

    def node_of(ca):
        t = ctx2thd.get(ca)
        if t is None:
            nid = "obj:MDL context 0x%x" % ca
            env.node(nid, "object", "MDL context without a session")
            return nid
        return msession_node(env, msess(t))

    # the wait graph
    wait_rows = []
    edges = {}
    for ca, (la, wty) in waits.items():
        l = locks[la]; lk = l["ptr"]
        ns, db, name = l["key"]
        obj = mdl_obj_text(ns, db, name)
        try:
            st = fld(lk, "m_strategy")
            ginc = mint(st["m_granted_incompatible"][wty]) or 0
            idx = mint(fld(lk, "m_current_waiting_incompatible_idx")) or 0
            winc = mint(st["m_waiting_incompatible"][idx][wty]) or 0
            bl = mdl_blockers(ca, wty, l["granted"], l["waiting"], ginc, winc)
        except Exception as ex:
            env.error("strategy bitmaps of %s: %s" % (obj, merr(ex)))
            bl = []
        edges[ca] = [b[0] for b in bl]
        s = msess(ctx2thd[ca])
        frm = node_of(ca)
        for c, rel, ty, d in bl:
            kind = mdl_edge_kind(ns, d, pending=(rel == "pending"))
            if rel == "holds":
                txt = "%s: wants %s; %s holds %s (%s)" % (obj, tname(wty), who(c), tname(ty), d)
            else:
                txt = "%s: wants %s; %s waits ahead for %s" % (obj, tname(wty), who(c), tname(ty))
            env.edge(frm, node_of(c), kind, object=txt, since_s=msince(now, s["start"]), evidence=RID)
        pos = [i + 1 for i, (c, _t) in enumerate(l["waiting"]) if c == ca]
        wait_rows.append({"session": "conn %s" % s["id"], "account": maccount(s), "wants": tname(wty), "object": obj,
                          "queue": pos[0] if pos else None,
                          "blocked_by": ", ".join("%s (%s %s)" % (who(c), "holds" if r == "holds" else "pending", tname(ty)) for c, r, ty, _d in bl) or "?",
                          "since": miso(s["start"]), "state": s["state"], "query": s["query"][:200]})

    for t, cls, wf in other:
        s = msess(t)
        if "Commit_order" in cls:
            what = "waits for COMMIT ORDER (replica worker); not a metadata lock: see mysql.replication"
            msession_node(env, s)
        elif "Wait_for_flush" in cls:
            what = "waits for a table flush (old TABLE_SHARE version)"
            try:
                sh = fld(wf.cast(gdb.lookup_type("Wait_for_flush").pointer()), "m_share")
                tbl = "%s.%s" % (mlex(fld(sh, "db")), mlex(fld(sh, "table_name")))
            except Exception as ex:
                tbl = "? (%s)" % merr(ex, 60)
            what += " of %s" % tbl
            oid = "obj:table flush %s" % tbl
            env.node(oid, "object", "flush of %s" % tbl, sub="FLUSH TABLES waits for old versions to close")
            env.edge(msession_node(env, s), oid, "table lock", object="flush of %s" % tbl,
                     since_s=msince(now, s["start"]), evidence=RID)
        else:
            what = "waits in the MDL deadlock graph on a %s" % cls
        wait_rows.append({"session": "conn %s" % s["id"], "account": maccount(s), "wants": "-", "object": what,
                          "queue": None, "blocked_by": "-", "since": miso(s["start"]), "state": s["state"],
                          "query": s["query"][:200]})

    env.section_table("Metadata lock waits", mcols("session:Session", "account:Account", "wants:Wants", "object:Object",
                                                   "queue:Queue #", "blocked_by:Blocked by", "since:Statement since",
                                                   "state:State", "query:Query"), wait_rows)
    qrows = []
    for a, l in locks.items():
        if not l["waiting"]:
            continue
        obj = mdl_obj_text(*l["key"])
        for c, ty, d, fast in l["granted"]:
            qrows.append({"object": obj, "pos": "granted", "session": who(c), "type": tname(ty), "duration": d,
                          "fast_path": "yes" if fast else ""})
        for i, (c, ty) in enumerate(l["waiting"]):
            qrows.append({"object": obj, "pos": "waiting #%d" % (i + 1), "session": who(c), "type": tname(ty),
                          "duration": "", "fast_path": ""})
    env.section_table("Locks with waiters, in queue order", mcols("object:Object", "pos:Position", "session:Session",
                                                                  "type:Type", "duration:Duration", "fast_path:Fast path"), qrows)
    rts = wait_roots(edges)
    rrows = []
    for r, n in sorted(rts.items(), key=lambda kv_: -kv_[1]):
        t = ctx2thd.get(r)
        s = msess(t) if t is not None else None
        rrows.append({"session": who(r), "behind": n, "state": s["state"] if s else "", "since": miso(s["start"]) if s else None,
                      "query": s["query"][:200] if s else ""})
    env.section_table("Roots (block others, wait for no metadata lock)", mcols("session:Session", "behind:Sessions behind",
                                                                              "state:State", "since:Statement since", "query:Query"), rrows)
    env.section_table("Tickets held", mcols("session:Session", "type:Type", "ns:Namespace", "object:Object",
                                            "duration:Duration", "fast_path:Fast path"), held[:5000])
    if len(held) > 5000:
        env.note("%d tickets: the first 5000 are listed" % len(held))
    env.section_kv("Summary", [mkv("Sessions", len(thds)), mkv("Locks seen", len(locks)),
                               mkv("Sessions waiting for a metadata lock", len(waits)),
                               mkv("Other waits in the MDL graph", len(other))])


def main():
    env = Env(RID)
    msetup()
    try:
        run(env)
    except Exception as ex:
        env.error("mysql.mdl: %s" % merr(ex))
    emit(env)


if __name__ == "__main__":
    main()
