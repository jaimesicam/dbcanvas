# mysql.sessions -- every session out of a mysqld core: id, account, peer (THD m_ip + peer_port when
# Vio::remote is empty, as it is for accepted TCP connections in 8.4), TLS, socket fd, network
# state (reading/writing), command, state, statement and since when, rows examined/sent, memory,
# transaction and LOCK TABLES state; per session the user variables, prepared statements, temporary
# tables, open tables with their lock type, the session settings that differ from the global ones,
# the statement history (performance_schema ring: what it ran BEFORE), and for a running query the
# tables and the access-path tree (the plan in use). Secrets are masked (spec section 12).
# Ported from coredump-lab-2026-12-19/mysql/scripts/03-sessions.py (run and matched on PS 8.4.13).
# Run: gdb -q -batch -nx -ex 'set pagination off' -x sessions.py /usr/sbin/mysqld core.PID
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

RID = "mysql.sessions"
BUDGET_S = 50.0          # detail (history, plan, user variables...) stops after this, the list does not
HIST_SHOW = 10


# ---- pure (unit-tested) ----
def decode_user_var(type_name, raw, length):
    """user_var_entry value: type_name is Item_result's name (STRING_RESULT, INT_RESULT, REAL_RESULT,
    DECIMAL_RESULT); raw the bytes at m_ptr -> python value or a short description"""
    if raw is None:
        return None
    if "STRING" in type_name:
        return bytes(raw[:length]).decode("utf-8", "replace")
    if "INT" in type_name:
        return struct.unpack("<q", bytes(raw[:8]))[0]
    if "REAL" in type_name:
        return struct.unpack("<d", bytes(raw[:8]))[0]
    return "<%s, %d bytes>" % (type_name.replace("_RESULT", "").lower(), length)


def net_state(n):
    return {0: "idle", 1: "reading", 2: "writing"}.get(n, "?")


def history_order(index, full, n):
    """the PFS statement history ring, oldest first"""
    if full:
        return list(range(index, n)) + list(range(0, index))
    return list(range(0, index))


# ---- reading ----
def vio_info(thd):
    r = {"fd": None, "type": "", "peer": None, "peer_how": "", "tls": None, "rw": "?"}
    net = fld(thd, "net")
    r["rw"] = net_state(mint(net["reading_or_writing"]))
    vio = net["vio"]
    if not mint(vio):
        try:
            vio = fld(thd, "active_vio")
        except Exception:
            pass
    if not mint(vio):
        return r
    r["fd"] = mint(fld(vio, "mysql_socket")["fd"])
    r["type"] = str(fld(vio, "type")).split("::")[-1].replace("VIO_TYPE_", "")
    try:
        r["tls"] = bool(mint(fld(vio, "ssl_arg")))
    except Exception:
        r["tls"] = r["type"] == "SSL"
    if "SOCKET" in r["type"]:
        r["peer"] = "unix socket"; r["peer_how"] = "Vio type"
        return r
    try:
        r["peer"] = msockaddr(mrd(int(fld(vio, "remote").address), 28)); r["peer_how"] = "Vio::remote"
    except Exception:
        r["peer"] = None
    if not r["peer"]:
        try:
            ip = msql(fld(fld(thd, "m_security_ctx"), "m_ip")); port = mint(fld(thd, "peer_port"))
            if ip:
                r["peer"] = "%s:%s" % (ip, port); r["peer_how"] = "THD m_ip + peer_port (Vio::remote empty)"
        except Exception:
            pass
    return r


def uservars(thd):
    out = []
    uve = gdb.lookup_type("user_var_entry").pointer()
    m = fld(thd, "user_vars")
    # node: next*, std::string key (32 bytes), then the mapped unique_ptr; with a deleter that is a
    # function pointer (unique_ptr_with_deleter) libstdc++ keeps {deleter, pointer}: entry at +48
    try:
        po = 48 if m.type.strip_typedefs().template_argument(1).sizeof == 16 else 40
    except Exception:
        po = 48
    for n in mumap(m, 10000):
        name = mstdstr(n + 8)
        e = gdb.Value(mu64(n + po)).cast(uve)
        if not mint(e):
            out.append((name, "NULL", None)); continue
        p = mint(fld(e, "m_ptr")); ln = mint(fld(e, "m_length")) or 0
        ty = str(fld(e, "m_type")).split("::")[-1]
        val = decode_user_var(ty, mrd(p, min(max(ln, 8), 4096)) if p else None, min(ln, 4096))
        out.append((name, ty.replace("_RESULT", "").lower(), val))
    return out


def clsname(c):
    if not mint(c):
        return ""
    nm = fld(c, "m_name")
    try:
        return cstr(nm["m_private_name"], 128)
    except Exception:
        return cstr(nm, 128)


def stmt_event(e):
    r = {}
    r["event_id"] = mint(fld(e, "m_event_id"))
    try: r["name"] = clsname(fld(e, "m_class"))
    except Exception: r["name"] = ""
    r["start"] = mint(fld(e, "m_timer_start")); r["end"] = mint(fld(e, "m_timer_end"))
    n = mint(fld(e, "m_sqltext_length")) or 0; p = mint(fld(e, "m_sqltext"))
    r["sql"] = mmask_sql(mrd(p, min(n, 1024)).decode("utf-8", "replace").replace("\n", " ")) if p and n else ""
    r["rows_sent"] = mint(fld(e, "m_rows_sent")); r["rows_examined"] = mint(fld(e, "m_rows_examined"))
    r["errno"] = mint(fld(e, "m_sql_errno"))
    return r


def pfs_wall(ns):
    """performance_schema timers on Linux builds are CLOCK_REALTIME ns (lab-verified on 8.4.13)"""
    return ns / 1e9 if ns and 1e18 < ns < 4e18 else None


def access_path(p, depth, out, seen):
    if not mint(p) or depth > 25 or int(p) in seen or len(out) > 200:
        return
    seen.add(int(p))
    ty = str(fld(p, "type")).split("::")[-1]
    line = "  " * depth + ty
    kids = []
    for a, b in (("m_num_output_rows", "m_cost"), ("num_output_rows", "cost")):
        try:
            line += " rows=%.0f cost=%.0f" % (float(fld(p, a)), float(fld(p, b))); break
        except Exception:
            pass
    try:
        u = fld(p, "u")[ty.lower()]
        for f in u.type.strip_typedefs().fields():
            v = u[f.name]; tn = str(f.type.strip_typedefs())
            if tn == "AccessPath *":
                kids.append(v)
            elif tn == "TABLE *" and mint(v):
                line += " table=%s" % cstr(fld(v, "alias"), 64)
            elif f.name in ("limit", "offset", "idx"):
                line += " %s=%s" % (f.name, mint(v))
    except Exception as ex:
        line += " (members: %s)" % merr(ex, 50)
    try:
        it = fld(p, "iterator")
        if mint(it):
            c = mvtable(int(it))
            if c:
                line += "  [%s]" % c
    except Exception:
        pass
    out.append(line)
    for k in kids:
        access_path(k, depth + 1, out, seen)


SV = ["questions", "bytes_sent", "bytes_received", "ha_read_rnd_next_count", "ha_read_next_count", "ha_read_key_count",
      "ha_write_count", "ha_update_count", "ha_delete_count", "created_tmp_tables", "created_tmp_disk_tables",
      "select_scan_count", "select_full_join_count", "filesort_rows"]
SKIP_VARS = ("pseudo_thread_id", "dynamic_variables", "rand_seed", "query_cache", "gtid_next", "original_commit",
             "immediate_server_version", "original_server_version", "binlog_row_value_options")


def var_diffs(thd, gvars_bytes, fields):
    try:
        b = mrd(int(fld(thd, "variables").address), len(gvars_bytes))
    except Exception:
        return []
    out = []
    for name, o, sz, kind in fields:
        a, g = b[o:o + sz], gvars_bytes[o:o + sz]
        if a != g:
            if kind == "f":
                out.append("%s=%s (global %s)" % (name, struct.unpack("<d", a)[0], struct.unpack("<d", g)[0]))
            else:
                fmt = {1: "<B", 2: "<H", 4: "<I", 8: "<Q"}[sz]
                out.append("%s=%s (global %s)" % (name, struct.unpack(fmt, a)[0], struct.unpack(fmt, g)[0]))
    return out


def var_fields():
    """numeric members of System_variables (no pointers): (name, offset, size, i|f)"""
    out = []
    T = gdb.lookup_type("System_variables").strip_typedefs()
    for f in T.fields():
        if f.is_base_class or not f.name or f.bitsize or any(f.name.startswith(s) for s in SKIP_VARS):
            continue
        ft = f.type.strip_typedefs()
        if ft.code in (gdb.TYPE_CODE_INT, gdb.TYPE_CODE_ENUM, gdb.TYPE_CODE_BOOL) and ft.sizeof in (1, 2, 4, 8):
            out.append((f.name, f.bitpos // 8, ft.sizeof, "i"))
        elif ft.code == gdb.TYPE_CODE_FLT and ft.sizeof == 8:
            out.append((f.name, f.bitpos // 8, 8, "f"))
    return out


def run(env):
    if not mcheck(env):
        return
    t0 = time.time()
    thds = mthds(env)
    if not thds:
        env.ok = False
        env.error("no sessions read")
        return
    now = mnow(env, thds)
    for t in thds:
        msess(t)
    hn, _how = mvar_int("events_statements_history_per_thread", 8, signed=True)
    if not hn or hn < 0 or hn > 10000:
        hn = 10
        env.field("history_size", "inferred", "events_statements_history_per_thread not readable: 10 assumed")
    try:
        gv = mev("global_system_variables")
        gvb = mrd(int(gv.address), gv.type.strip_typedefs().sizeof)
        vf = var_fields()
    except Exception as ex:
        gvb = None; vf = []
        env.field("settings_diff", "absent", "global_system_variables / System_variables: %s" % merr(ex))
    rows, uv_rows, ps_rows, tmp_rows, ot_rows, hist_rows, cnt_rows = [], [], [], [], [], [], []
    plans = []
    detail_stopped = None
    errs = MErrs()
    for t in thds:
        s = msess(t)
        nid = msession_node(env, s)
        r = {"id": s["id"], "account": maccount(s), "db": s["db"], "command": s["command"], "state": s["state"],
             "since": miso(s["start"]), "time_s": msince(now, s["start"]) if s["command"] not in ("Sleep", None) else None,
             "query": s["query"][:1000], "lwp": s["lwp"]}
        try:
            v = vio_info(t)
            r.update({"peer": v["peer"], "fd": v["fd"], "tls": v["tls"], "net": v["rw"], "conn": v["type"]})
            if v["peer"] and v["peer"] != "unix socket" and v["rw"] == "writing" and s["command"] == "Query":
                pid = "peer:%s" % v["peer"]
                env.node(pid, "peer", "client %s" % v["peer"], sub="TLS" if v["tls"] else "TCP")
                env.edge(nid, pid, "network", object="sending to the client (net=writing, fd %s%s)" % (v["fd"], ", TLS" if v["tls"] else ""),
                         since_s=msince(now, s["start"]), evidence=RID)
        except Exception as ex:
            errs.add("connection", "conn %s" % s["id"], ex)
        try:
            ss = mint(fld(t, "server_status")) or 0
            r["in_trx"] = bool(ss & 1); r["autocommit"] = bool(ss & 2)
        except Exception: pass
        try: r["killed"] = str(matom(fld(t, "killed"))).split("::")[-1]
        except Exception: pass
        try: r["examined"] = mint(fld(t, "m_examined_row_count")); r["sent"] = mint(fld(t, "m_sent_row_count"))
        except Exception: pass
        try: r["lock_tables"] = str(fld(t, "locked_tables_mode")).split("::")[-1].replace("LTM_", "")
        except Exception: pass
        try:
            r["mem_root"] = mint(fld(t, "main_mem_root")["m_allocated_size"])
            mc = fld(t, "m_mem_cnt"); r["mem_counted"] = mint(mc["mem_counter"])
        except Exception: pass
        rows.append(r)
        if time.time() - t0 > BUDGET_S:
            if detail_stopped is None:
                detail_stopped = s["id"]
            continue
        acct = "conn %s" % s["id"]
        if gvb is not None and vf:
            d = var_diffs(t, gvb, vf)
            if d:
                r["settings"] = "; ".join(d[:20])
        try:
            for name, ty, val in uservars(t):
                uv_rows.append({"session": acct, "name": "@" + name, "type": ty,
                                "value": mask(name, val if not isinstance(val, str) else val[:500])})
        except Exception as ex:
            errs.add("user variables", acct, ex)
        try:
            PSp = gdb.lookup_type("Prepared_statement").pointer()
            for nd in mumap(fld(t, "stmt_map")["st_hash"], 10000):
                ps = gdb.Value(mu64(nd + 16)).cast(PSp)
                ps_rows.append({"session": acct, "id": mint(fld(ps, "m_id")), "name": mlex(fld(ps, "m_name")),
                                "params": mint(fld(ps, "m_param_count")), "sql": mmask_sql(mlex(fld(ps, "m_query_string"), 2000))})
        except Exception as ex:
            errs.add("prepared statements", acct, ex)
        try:
            for tb in mlist(fld(t, "temporary_tables"), "next", 1000):
                sh = fld(tb, "s")
                tmp_rows.append({"session": acct, "table": "%s.%s" % (mlex(fld(sh, "db")), mlex(fld(sh, "table_name"))),
                                 "path": mlex(fld(sh, "path"))})
        except Exception as ex:
            errs.add("temporary tables", acct, ex)
        try:
            for tb in mlist(fld(t, "open_tables"), "next", 1000):
                sh = fld(tb, "s")
                ot_rows.append({"session": acct, "table": "%s.%s" % (mlex(fld(sh, "db")), mlex(fld(sh, "table_name"))),
                                "alias": cstr(fld(tb, "alias"), 64),
                                "lock": str(fld(tb, "reginfo")["lock_type"]).split("::")[-1].replace("TL_", "")})
        except Exception as ex:
            errs.add("open tables", acct, ex)
        try:
            sv = fld(t, "status_var")
            c = {"session": acct}
            for k in SV:
                try:
                    v = mint(sv[k])
                    if v:
                        c[k] = v
                except Exception:
                    pass
            if len(c) > 1:
                cnt_rows.append(c)
        except Exception: pass
        # performance_schema: current statement and the history ring
        try:
            p = matom(fld(t, "m_psi"))
            if mint(p):
                p = p.cast(gdb.lookup_type("PFS_thread").pointer())
                cnt = mint(fld(p, "m_events_statements_count")) or 0
                stack = fld(p, "m_statement_stack")
                if cnt > 0 and mint(stack):
                    e = stmt_event(stack)
                    r["digest_stmt"] = e["name"]
                hist = fld(p, "m_statements_history")
                if mint(hist):
                    full = bool(mint(fld(p, "m_statements_history_full")))
                    idx = mint(fld(p, "m_statements_history_index")) or 0
                    seq = history_order(idx, full, hn)[-HIST_SHOW:]
                    for k, i in enumerate(seq):
                        e = stmt_event(hist + i)
                        st = pfs_wall(e["start"])
                        hist_rows.append({"session": acct, "n": k + 1, "event_id": e["event_id"], "start": miso(st),
                                          "ms": round((e["end"] - e["start"]) / 1e6, 3) if e["end"] and e["start"] else None,
                                          "examined": e["rows_examined"], "sent": e["rows_sent"], "errno": e["errno"],
                                          "class": e["name"].replace("statement/", ""), "sql": e["sql"][:500]})
        except Exception as ex:
            errs.add("performance_schema", acct, ex)
        # running statement: its tables and the access path in use
        try:
            if s["command"] == "Query" and s["query"] and not s["state"].startswith("User sleep"):
                lex = fld(t, "lex")
                tabs = []
                for tr in mlist(fld(lex, "query_tables"), "next_global", 64):
                    tabs.append("%s.%s AS %s" % (cstr(fld(tr, "db"), 64), cstr(fld(tr, "table_name"), 64), cstr(fld(tr, "alias"), 64)))
                lines = []
                unit = fld(lex, "unit")
                if mint(unit):
                    rp = fld(unit, "m_root_access_path")
                    if mint(rp):
                        access_path(rp, 0, lines, set())
                if tabs or lines:
                    plans.append("conn %s: %s\n  tables: %s\n%s" % (s["id"], s["query"][:300], ", ".join(tabs) or "-",
                                                                   "\n".join("  " + l for l in lines) if lines else "  (no access path: not optimized yet, or not a SELECT/DML plan)"))
        except Exception as ex:
            errs.add("plan", acct, ex)
    errs.flush(env)
    if detail_stopped is not None:
        env.note("per-session detail stopped after %.0f s at conn %s; the session list is complete" % (BUDGET_S, detail_stopped))
    env.section_table("Sessions", mcols("id:Id", "account:Account", "peer:Peer", "conn:Connection", "tls:TLS", "fd:fd",
                                        "net:Net", "db:Db", "command:Command", "state:State", "since:Since", "time_s:Time (s)",
                                        "query:Query", "in_trx:In trx", "autocommit:Autocommit", "lock_tables:LOCK TABLES",
                                        "examined:Rows examined", "sent:Rows sent", "killed:Killed", "mem_root:Mem root bytes",
                                        "mem_counted:Memory counted", "lwp:LWP", "settings:Settings not global"), rows)
    env.section_table("User variables", mcols("session:Session", "name:Name", "type:Type", "value:Value"), uv_rows)
    env.section_table("Prepared statements", mcols("session:Session", "id:Id", "name:Name", "params:Params", "sql:SQL"), ps_rows)
    env.section_table("Temporary tables", mcols("session:Session", "table:Table", "path:Path"), tmp_rows)
    env.section_table("Open tables", mcols("session:Session", "table:Table", "alias:Alias", "lock:Lock type"), ot_rows)
    env.section_table("Statement history (performance_schema, oldest first)",
                      mcols("session:Session", "n:#", "event_id:Event", "start:Started", "ms:Duration (ms)", "examined:Rows examined",
                            "sent:Rows sent", "errno:Error", "class:Statement", "sql:SQL"), hist_rows)
    env.section_table("Session counters (status_var, non-zero)", mcols("session:Session", *["%s:%s" % (k, k) for k in SV]), cnt_rows)
    env.text("Plans of running statements (lex->unit->m_root_access_path)", "\n\n".join(plans) if plans else "no statement with a plan was running")
    env.field("peer", "read", "Vio::remote; for accepted TCP connections in 8.4 it is empty and THD m_ip + peer_port are used")
    env.field("history_start", "inferred", "performance_schema timers taken as CLOCK_REALTIME ns (true on the Linux builds the lab read)")
    env.field("plan_position", "absent", "which iterator the thread is in needs its frames: open its stack (any.threads / the thread view)")
    env.field("user_variables", "read", "values whose name looks like a secret are masked; statement text has IDENTIFIED BY / PASSWORD literals masked")


def main():
    env = Env(RID)
    msetup()
    try:
        run(env)
    except Exception as ex:
        env.error("mysql.sessions: %s" % merr(ex))
    emit(env)


if __name__ == "__main__":
    main()
