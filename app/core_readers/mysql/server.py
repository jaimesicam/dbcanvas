# mysql.server -- the server as a whole, out of a mysqld core: identity (version, host, uuid, server
# id, port, datadir), start time and uptime (against the best "now" found), SHOW GLOBAL STATUS rebuilt
# (global_status_var + every session's status_var, named through all_status_vars; SHOW_FUNC entries
# cannot run in a core), a few InnoDB counters, the top statements since start (performance_schema
# digest table), plugins, and the variables that are not at their compiled default.
# Built to finish within ~60 s: per-session counters and the digest array are read as raw bytes and
# unpacked (the lab's field-by-field version took 5 min). Memory by instrument and table caches are
# in mysql.server.memory.
# Ported from coredump-lab-2026-12-19/mysql/scripts/05-server.py (partly matched on PS 8.4.13).
# Run: gdb -q -batch -nx -ex 'set pagination off' -x server.py /usr/sbin/mysqld core.PID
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

RID = "mysql.server"
BUDGET_S = 55.0
GET = {1: "NO_ARG", 2: "BOOL", 3: "INT", 4: "UINT", 5: "LONG", 6: "ULONG", 7: "LL", 8: "ULL", 9: "STR", 10: "STR_ALLOC",
       11: "DISABLED", 12: "ENUM", 13: "SET", 14: "DOUBLE", 15: "FLAGSET", 16: "PASSWORD"}


# ---- pure (unit-tested) ----
def decode_set(value, names):
    """a SET/FLAGSET bitmask -> 'A,B' with the typelib's names"""
    return ",".join(n for i, n in enumerate(names) if value >> i & 1)


def sum_status(blobs, fields):
    """blobs: raw System_status_var images (global + each session); fields: [(offset, size, 'i'|'f')]
    -> {offset: total}"""
    tot = {}
    for b in blobs:
        for o, sz, k in fields:
            if o + sz > len(b):
                continue
            if k == "f":
                v = struct.unpack_from("<d", b, o)[0]
            else:
                v = struct.unpack_from("<Q" if sz == 8 else "<I", b, o)[0]
            tot[o] = tot.get(o, 0) + v
    return tot


def top_digests(rows, n=25):
    """rows: dicts with 'sum' (timer sum) -> the n with the largest total time"""
    return sorted((r for r in rows if r.get("count")), key=lambda r: -(r.get("sum") or 0))[:n]


# ---- reading ----
def status_fields():
    T = gdb.lookup_type("System_status_var").strip_typedefs()
    out = []
    for f in T.fields():
        ft = f.type.strip_typedefs(); o = f.bitpos // 8
        if ft.code == gdb.TYPE_CODE_INT and ft.sizeof in (4, 8):
            out.append((o, ft.sizeof, "i"))
        elif ft.code == gdb.TYPE_CODE_FLT and ft.sizeof == 8:
            out.append((o, 8, "f"))
        elif ft.code == gdb.TYPE_CODE_ARRAY:
            et = ft.target().strip_typedefs()
            if et.code == gdb.TYPE_CODE_INT and et.sizeof == 8:
                lo, hi = ft.range()
                out.extend((o + 8 * i, 8, "i") for i in range(hi - lo + 1))
    return T.sizeof, out


def show_vars(env, tot, deadline):
    """walk all_status_vars -> rows [{name, value, how}], number of SHOW_FUNC entries skipped"""
    sv = mev("all_status_vars")
    try:
        s0, n, et = mvec(sv); base = gdb.Value(s0).cast(et.pointer())
    except Exception:
        base, n = mprealloc(sv, gdb.lookup_type("SHOW_VAR"))
    rows = []; skipped = [0]
    SVp = gdb.lookup_type("SHOW_VAR").pointer()

    def walk(base, n, prefix, depth):
        for i in range(n):
            if time.time() > deadline:
                return
            e = base[i]
            nm = cstr(e["name"], 100)
            if not nm:
                break
            ty = str(e["type"]).split("::")[-1]; val = mint(e["value"]); full = prefix + nm
            try:
                if ty in ("SHOW_LONG_STATUS", "SHOW_LONGLONG_STATUS"):
                    v = tot.get(val, 0); how = "global_status_var + sessions"
                elif ty == "SHOW_DOUBLE_STATUS":
                    v = tot.get(val, 0.0); how = "global_status_var + sessions"
                elif ty in ("SHOW_LONG", "SHOW_LONG_NOFLUSH", "SHOW_LONGLONG", "SHOW_HA_ROWS", "SHOW_SIGNED_LONG", "SHOW_SIGNED_LONGLONG"):
                    v = mi64(val) if "SIGNED" in ty else mu64(val); how = "global"
                elif ty in ("SHOW_INT", "SHOW_SIGNED_INT"):
                    v = mi32(val) if "SIGNED" in ty else mu32(val); how = "global"
                elif ty in ("SHOW_BOOL", "SHOW_MY_BOOL"):
                    v = "ON" if mrd(val, 1)[0] else "OFF"; how = "global"
                elif ty == "SHOW_CHAR":
                    v = mcstr_at(val, 200); how = "global"
                elif ty == "SHOW_CHAR_PTR":
                    v = mcstr_at(mu64(val), 200); how = "global"
                elif ty == "SHOW_DOUBLE":
                    v = mf64(val); how = "global"
                elif ty == "SHOW_ARRAY" and depth < 3:
                    walk(gdb.Value(val).cast(SVp), 2000, full + "_", depth + 1); continue
                else:
                    skipped[0] += 1; continue
                rows.append({"name": full, "value": v, "how": how})
            except Exception:
                skipped[0] += 1
    walk(base, n, "", 0)
    return rows, skipped[0]


def read_opt(v, opt):
    vt = (mint(opt["var_type"]) or 0) & 127; a = mint(opt["value"])
    k = GET.get(vt, str(vt))
    if not a:
        return None, "no value pointer"
    cls = None
    if k in ("BOOL", "ULL", "NO_ARG") or vt == 0:
        cls = mvtable(int(v))
        if cls == "Sys_var_bit":
            bv = mu64(a) & (mint(fld(v, "bitmask")) or 0)
            rev = bool(mint(fld(v, "reverse_semantics")))
            return ("ON" if (bool(bv) != rev) else "OFF"), "Sys_var_bit: option_bits & bitmask"
    if k == "BOOL": return ("ON" if mrd(a, 1)[0] else "OFF"), None
    if k == "INT": return mi32(a), None
    if k == "UINT": return mu32(a), None
    if k in ("LONG", "LL"): return mi64(a), None
    if k == "DOUBLE": return mf64(a), None
    if k in ("STR", "STR_ALLOC"): return mcstr_at(mu64(a), 300), None
    if k == "PASSWORD": return "<masked>", None
    if k in ("ENUM", "SET", "FLAGSET"):
        x = mu64(a) if k != "ENUM" else mu64(a) & 0xffffffff
        try:
            tl = opt["typelib"]
            names = [cstr(tl["type_names"][i], 64) for i in range(mint(tl["count"]) or 0)]
            if k == "ENUM":
                return (names[x] if x < len(names) else x), None
            return decode_set(x, names), None
        except Exception:
            return x, None
    if k in ("ULONG", "ULL"): return mu64(a), None
    cls = cls or mvtable(int(v))
    if "charset" in cls.lower() or "struct" in cls.lower():
        try:
            cs = gdb.Value(mu64(a)).cast(gdb.lookup_type("CHARSET_INFO").pointer())
            for n in ("m_coll_name", "coll_name", "csname"):
                try:
                    return cstr(fld(cs, n), 64), "%s: name of the CHARSET_INFO" % cls
                except Exception:
                    pass
        except Exception:
            pass
    return None, "type %s (%s): value not at option.value" % (k, cls or "?")


def run(env):
    if not mcheck(env):
        return
    t0 = time.time(); deadline = t0 + BUDGET_S
    thds = mthds(env)
    now = mnow(env, thds)
    items = []
    for label, expr, kind in (("Version", "server_version", "s"), ("Hostname", "glob_hostname", "s"),
                              ("Server UUID", "server_uuid", "s"), ("Server id", "server_id", "i"),
                              ("Port", "mysqld_port", "i"), ("Data directory", "mysql_real_data_home", "s")):
        try:
            v = mev(expr)
            items.append(mkv(label, cstr(v, 512) if kind == "s" else mint(v)))
            if label == "Version":
                env.fact("version", cstr(v, 64))
        except Exception:
            if kind == "i":
                x, how = mvar_int(expr, 4)
                items.append(mabsent(label, how) if x is None else mkv(label, x, "inferred", how))
            else:
                items.append(mabsent(label, "not readable"))
    env.fact("engine", "mysql")
    st, how = mvar_int("server_start_time", 8)
    if st:
        items.append(mkv("Started", miso(st), "read" if how == "read" else "inferred", None if how == "read" else how))
        if now:
            exact = writer_at() is not None and abs(writer_at() - now) < 0.001
            items.append(mkv("Uptime at the core (s)", int(now - st), "inferred",
                             "the core writer's clock minus server_start_time" if exact else "at least: newest wall-clock time found in the core minus server_start_time"))
    else:
        items.append(mabsent("Started", how))
    items.append(mkv("Sessions", len(thds)))
    env.section_kv("Server", items)

    # SHOW GLOBAL STATUS
    try:
        size, fields = status_fields()
        g = mev("global_status_var")
        blobs = [mrd(int(g.address), size)]
        for t in thds:
            try:
                blobs.append(mrd(int(fld(t, "status_var").address), size))
            except Exception:
                pass
        tot = sum_status(blobs, fields)
        rows, skipped = show_vars(env, tot, deadline)
        rows = [r for r in rows if r["value"] not in (0, 0.0, "", "OFF")]
        env.section_table("Global status (non-zero)", mcols("name:Variable", "value:Value", "how:From"), rows)
        env.field("status", "read", "global_status_var + %d sessions' status_var, named by all_status_vars" % (len(blobs) - 1))
        env.field("status_func", "absent", "%d SHOW_FUNC variables need the server to run code; a core cannot" % skipped)
    except Exception as ex:
        env.error("global status: %s" % merr(ex))

    # InnoDB, briefly (mysql.innodb.* readers go deeper)
    ii = []
    for label, expr in (("History list length", "trx_sys->rseg_history_len"), ("LSN flushed to disk", "log_sys->flushed_to_disk_lsn"),
                        ("Last checkpoint LSN", "log_sys->last_checkpoint_lsn"), ("Buffer pool size (bytes)", "srv_buf_pool_size"),
                        ("Row lock waits now", "srv_stats.n_lock_wait_current_count"), ("Row lock waits since start", "srv_stats.n_lock_wait_count")):
        try:
            v = mev(expr)
            try:
                arr = v["m_counter"]; lo, hi = arr.type.strip_typedefs().range()
                x = sum(mint(matom(arr[i])) or 0 for i in range(hi + 1))     # ib_counter_t: sum the slots
            except Exception:
                x = mint(matom(v))
            ii.append(mkv(label, x))
        except Exception as ex:
            ii.append(mabsent(label, merr(ex, 80)))
    ii.append(mkv("Innodb_* status (export_vars)", "not shown", "absent",
                  "export_vars holds the values of the LAST SHOW STATUS, not of the crash"))
    env.section_kv("InnoDB", ii)

    # digests
    try:
        arr = mev("statements_digest_stat_array")
        n, _h = mvar_int("digest_max", 8, signed=True)
        if mint(arr) and n and 0 < n < 10000000:
            ET = arr.type.strip_typedefs().target().strip_typedefs(); esz = ET.sizeof
            O = {}
            for k, p in (("count", "m_stat.m_timer1_stat.m_count"), ("sum", "m_stat.m_timer1_stat.m_sum"),
                         ("examined", "m_stat.m_rows_examined"), ("sent", "m_stat.m_rows_sent"),
                         ("first", "m_first_seen"), ("last", "m_last_seen"), ("hash", "m_digest_key.m_hash"),
                         ("qs", "m_query_sample"), ("qsl", "m_query_sample_length")):
                try:
                    O[k] = moff(ET, p)[0]
                except Exception:
                    pass
            # B8: both or neither (a found name with no length field left O["schema_len"] unset)
            for a, b in (("m_digest_key.m_schema_name.m_data", "m_digest_key.m_schema_name.m_length"),
                         ("m_digest_key.m_schema_name", "m_digest_key.m_schema_name_length"),
                         ("m_digest_key.m_schema_name", None)):
                try:
                    so = moff(ET, a)[0]
                    sl = moff(ET, b)[0] if b else None
                except Exception:
                    continue
                O["schema"] = so
                if sl is not None: O["schema_len"] = sl
                break
            drows = []
            step = max(1, (1 << 20) // esz)
            base = int(arr)
            for s0 in range(0, n, step):
                if time.time() > deadline:
                    env.note("digest table: stopped at the time budget after %d of %d entries" % (s0, n)); break
                cnt = min(step, n - s0)
                blob = mrd(base + s0 * esz, cnt * esz)
                for j in range(cnt):
                    o = j * esz
                    c = struct.unpack_from("<Q", blob, o + O["count"])[0]
                    if not c:
                        continue
                    r = {"count": c, "sum": struct.unpack_from("<Q", blob, o + O["sum"])[0], "addr": base + (s0 + j) * esz}
                    for k in ("examined", "sent", "first", "last"):
                        if k in O:
                            r[k] = struct.unpack_from("<Q", blob, o + O[k])[0]
                    if "hash" in O:
                        r["digest"] = bytes(blob[o + O["hash"]:o + O["hash"] + 32]).hex()
                    if "schema" in O:
                        raw = bytes(blob[o + O["schema"]:o + O["schema"] + 64])
                        if "schema_len" in O:
                            raw = raw[:min(struct.unpack_from("<I", blob, o + O["schema_len"])[0], 64)]
                        r["schema"] = raw.split(b"\0", 1)[0].decode("utf-8", "replace")
                    if "qs" in O:
                        r["qs"] = struct.unpack_from("<Q", blob, o + O["qs"])[0]
                        r["qsl"] = struct.unpack_from("<I", blob, o + O["qsl"])[0] if "qsl" in O else 0
                    drows.append(r)
            top = top_digests(drows, 25)
            out = []
            for r in top:
                sample = ""
                if r.get("qs") and r.get("qsl"):
                    try:
                        sample = mmask_sql(mrd(r["qs"], min(r["qsl"], 1024)).decode("utf-8", "replace"))
                    except Exception:
                        pass
                out.append({"count": r["count"], "total_s": round(r["sum"] / 1e9, 3), "examined": r.get("examined"),
                            "sent": r.get("sent"), "first": miso(r["first"] / 1e6) if r.get("first") else None,
                            "last": miso(r["last"] / 1e6) if r.get("last") else None, "schema": r.get("schema", ""),
                            "digest": r.get("digest", "")[:32], "sample": sample})
            env.section_table("Top statements since start (by total time)", mcols("count:Count", "total_s:Total (s)",
                                                                                 "examined:Rows examined", "sent:Rows sent",
                                                                                 "first:First seen", "last:Last seen",
                                                                                 "schema:Schema", "digest:Digest", "sample:Sample"), out)
            env.field("digest_total", "inferred", "m_timer1_stat.m_sum taken as ns (the table shows ps: x1000)")
        else:
            env.field("digests", "absent", "statements_digest_stat_array or digest_max not readable")
    except Exception as ex:
        env.error("digest table: %s" % merr(ex))

    # plugins
    try:
        try:
            pa = mev("plugin_array")
            if pa.is_optimized_out: raise gdb.error("optimized out")
        except Exception:
            pa = static_var("plugin_array")[0]      # B8: through its address when gdb has no location
        p = pa.dereference() if pa.type.strip_typedefs().code == gdb.TYPE_CODE_PTR else pa
        base, n = mprealloc(p, gdb.lookup_type("st_plugin_int").pointer())
        prow = []
        for i in range(min(n, 2000)):
            pl = base[i]
            if not mint(pl):
                continue
            dl = fld(pl, "plugin_dl")
            try:
                state = mint(fld(pl, "state"))
            except Exception:
                state = None
            prow.append({"name": mlex(fld(pl, "name")), "library": mlex(fld(dl, "dl")) if mint(dl) else "built-in",
                         "state": {1: "FREED", 2: "DELETED", 4: "UNINITIALIZED", 8: "READY", 16: "DYING", 32: "DISABLED", 64: "WAITING_FOR_UPGRADE"}.get(state, state)})
        env.section_table("Plugins", mcols("name:Plugin", "library:Library", "state:State"), prow)
    except Exception as ex:
        env.error("plugins: %s" % merr(ex))

    # variables not at their compiled default
    vrows = []; nvar = 0; stopped = False
    try:
        for v in mlist(mev("all_sys_vars")["first"], "next", 5000):
            if time.time() > deadline:
                stopped = True; break
            nvar += 1
            try:
                src = str(fld(v, "source")["m_source"]).split("::")[-1]
            except Exception:
                src = "?"
            if src == "COMPILED":
                continue
            nm = mlex(fld(v, "name"))
            try:
                val, why = read_opt(v, fld(v, "option"))
            except Exception as ex:
                val, why = None, merr(ex, 60)
            vrows.append({"name": nm, "value": mask(nm, val), "source": src,
                          "state": "absent" if val is None else ("inferred" if why else "read"), "why": why or ""})
        env.section_table("Variables not at their compiled default", mcols("name:Variable", "value:Value", "source:Source",
                                                                          "state:State", "why:Why"), vrows)
        env.field("variables", "read", "%d static variables (all_sys_vars chain)%s" % (nvar, "; stopped at the time budget" if stopped else ""))
        env.field("plugin_variables", "absent", "plugin variables (InnoDB's among them) are in dynamic_system_variable_hash, "
                  "which was optimized out on the lab's build")
    except Exception as ex:
        env.error("variables: %s" % merr(ex))


def main():
    env = Env(RID)
    msetup()
    try:
        run(env)
    except Exception as ex:
        env.error("mysql.server: %s" % merr(ex))
    emit(env)


if __name__ == "__main__":
    main()
