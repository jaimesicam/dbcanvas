# mysql.errorlog -- the error-log events the server still held in memory (the ring buffer behind
# performance_schema.error_log), oldest first, and the last fatal line parsed into facts.assertion
# (file, line, text). The newest event is a lower bound of "now".
# Both labs (PS 8.4.13 aarch64) found ring_buffer_read / ring_buffer_start "optimized out", which made
# today's reader return nothing. This one takes the pointers from the ELF symbol table when the debug
# info has no location, reads the whole ring in one go, and finds the events by their error code
# ("MY-......") instead of walking from the read pointer, so it also works with only ring_buffer_start.
# NOT run on a core yet (written from the server source and the lab's failure).
# Run: gdb -q -batch -nx -ex 'set pagination off' -x errorlog.py /usr/sbin/mysqld core.PID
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

RID = "mysql.errorlog"
PRIO = {0: "System", 1: "Error", 2: "Warning", 3: "Note"}
DEFAULT_RING = 5 * 1024 * 1024
MAX_ROWS = 3000


# ---- pure (unit-tested) ----
def parse_event(buf, off, lay):
    """the event whose header starts at buf[off] -> dict, or None when it is not a whole, plausible
    event. lay: offsets/sizes of log_sink_pfs_event (ts, thread, prio, prio_size, code, code_len, subsys,
    subsys_len, mlen, hdr)."""
    if off < 0 or off + lay["hdr"] > len(buf):
        return None
    ts = struct.unpack_from("<Q", buf, off + lay["ts"])[0]
    if not (946684800000000 <= ts <= 4102444800000000):        # 2000..2100, in microseconds
        return None
    mlen = struct.unpack_from("<I", buf, off + lay["mlen"])[0]
    cl = struct.unpack_from("<I", buf, off + lay["code_len"])[0]
    sl = struct.unpack_from("<I", buf, off + lay["subsys_len"])[0]
    if not (0 < mlen <= 65536) or cl > 16 or sl > 16:
        return None
    end = off + lay["hdr"] + mlen
    if end >= len(buf) or buf[end] != 0:
        return None                                            # tail overwritten: not a whole event
    pfmt = "<Q" if lay["prio_size"] == 8 else "<I"
    return {"off": off, "ts": ts, "thread": struct.unpack_from("<Q", buf, off + lay["thread"])[0],
            "prio": struct.unpack_from(pfmt, buf, off + lay["prio"])[0],
            "code": bytes(buf[off + lay["code"]:off + lay["code"] + cl]).decode("ascii", "replace"),
            "subsys": bytes(buf[off + lay["subsys"]:off + lay["subsys"] + sl]).decode("ascii", "replace"),
            "msg": bytes(buf[off + lay["hdr"]:end]).decode("utf-8", "replace"), "size": lay["hdr"] + mlen + 1}


def scan_ring(buf, lay):
    """every whole event in the ring bytes, found by its error code, oldest first"""
    out = {}
    i = buf.find(b"MY-")
    while i >= 0:
        e = parse_event(buf, i - lay["code"], lay)
        if e is not None and e["code"].startswith("MY-"):
            out[e["off"]] = e
        i = buf.find(b"MY-", i + 1)
    return sorted(out.values(), key=lambda e: (e["ts"], e["off"]))


def in_kept(off, read, write, size):
    """is offset off inside the live part [read, write) of a ring of `size` bytes?"""
    if read is None or write is None:
        return None
    if read <= write:
        return read <= off < write
    return off >= read or off < write


_A80 = re.compile(r"Assertion failure:\s*([\w./+-]+):(\d+)(?::(.*?))?(?:\s+thread\s+\d+)?\s*$", re.S)
_A57 = re.compile(r"Assertion failure in thread \d+ in file (\S+) line (\d+)")
_F57 = re.compile(r"Failing assertion:\s*(.*)")


def parse_assertion(events):
    """events oldest first [(ts_us, msg)] -> {"file", "line", "text", "expr", "ts"} of the LAST fatal
    line, or None. 8.x: 'Assertion failure: srv0srv.cc:2089:ib::fatal triggered thread N', with the
    reason in the '[FATAL] ...' line before it; 5.7: 'Assertion failure in thread N in file F line L'
    followed by 'Failing assertion: expr'."""
    for i in range(len(events) - 1, -1, -1):
        ts, msg = events[i]
        m = _A80.search(msg)
        if m:
            expr = (m.group(3) or "").strip()
            text = expr
            if not expr or "ib::fatal" in expr:
                for j in range(i - 1, max(-1, i - 6), -1):
                    if "[FATAL]" in events[j][1]:
                        text = events[j][1].split("[FATAL]", 1)[1].strip()
                        break
            return {"file": m.group(1), "line": int(m.group(2)), "text": text, "expr": expr, "ts": ts}
        m = _A57.search(msg)
        if m:
            expr = ""
            for j in range(i + 1, min(len(events), i + 4)):
                f = _F57.search(events[j][1])
                if f:
                    expr = f.group(1).strip(); break
            return {"file": m.group(1), "line": int(m.group(2)), "text": expr, "expr": expr, "ts": ts}
        if "[FATAL]" in msg:
            return {"file": None, "line": None, "text": msg.split("[FATAL]", 1)[1].strip(), "expr": "", "ts": ts}
    return None


def kind_hint(assertion):
    if assertion and assertion.get("text") and ("Semaphore wait has lasted" in assertion["text"] or "appears to be hung" in assertion["text"]):
        return "hang-abort"
    return None


# ---- reading ----
def layout():
    ET = gdb.lookup_type("log_sink_pfs_event").strip_typedefs()
    lay = {"hdr": ET.sizeof}
    names = {"ts": "m_timestamp", "thread": "m_thread_id", "prio": "m_prio", "code": "m_error_code",
             "code_len": "m_error_code_length", "subsys": "m_subsys", "subsys_len": "m_subsys_length",
             "mlen": "m_message_length"}
    for k, n in names.items():
        f = [x for x in ET.fields() if x.name == n]
        if not f:
            raise gdb.error("log_sink_pfs_event has no %s" % n)
        lay[k] = f[0].bitpos // 8
        if k == "prio":
            lay["prio_size"] = f[0].type.strip_typedefs().sizeof
    return lay


def read_buf(start, size, env):
    try:
        return mrd(start, size)
    except Exception:
        out = bytearray()
        bad = 0
        for o in range(0, size, 65536):
            n = min(65536, size - o)
            try:
                out += mrd(start + o, n)
            except Exception:
                out += b"\x00" * n; bad += 1
        if bad:
            env.note("%d chunk(s) of 64 KiB of the ring were not readable in the core (zero-filled)" % bad)
        return bytes(out)


def run(env):
    if not mcheck(env):
        return
    try:
        lay = layout()
    except Exception as ex:
        env.ok = False
        env.error("needs debuginfo: type log_sink_pfs_event: %s" % merr(ex))
        return
    vals = {}
    for n in ("ring_buffer_start", "ring_buffer_end", "ring_buffer_read", "ring_buffer_write",
              "log_sink_pfs_buffered_events", "log_sink_pfs_buffered_bytes", "log_sink_pfs_expired_events"):
        v, how = mvar_int(n)
        vals[n] = v
        env.field(n, "read" if v is not None and how == "read" else ("inferred" if v is not None else "absent"),
                  None if how == "read" else how)
    start = vals["ring_buffer_start"]
    if not start:
        env.ok = False
        env.error("ring_buffer_start not found (debug info and symbol table): the in-memory error log cannot be read")
        return
    end = vals["ring_buffer_end"]
    if end and start < end <= start + (256 << 20):
        size = end - start
    else:
        size = DEFAULT_RING
        env.field("ring_size", "inferred", "ring_buffer_end unknown: %d bytes assumed" % size)
    buf = read_buf(start, size, env)
    evs = scan_ring(buf, lay)
    rd_, wr = vals["ring_buffer_read"], vals["ring_buffer_write"]
    rows = []
    kept = 0
    for e in evs:
        k = in_kept(e["off"], (rd_ - start) if rd_ else None, (wr - start) if wr else None, size)
        if k:
            kept += 1
        rows.append({"ts": miso(e["ts"] / 1e6), "prio": PRIO.get(e["prio"], e["prio"]), "code": e["code"],
                     "subsys": e["subsys"], "thread": e["thread"], "message": mmask_sql(e["msg"])[:4000],
                     "kept": "" if k is None else ("yes" if k else "expired (still in memory)")})
    if len(rows) > MAX_ROWS:
        env.note("%d events found: the newest %d are listed" % (len(rows), MAX_ROWS))
        rows = rows[-MAX_ROWS:]
    env.section_table("Error log events held in memory (oldest first)",
                      mcols("ts:Time (UTC)", "prio:Priority", "code:Code", "subsys:Subsystem", "thread:Thread",
                            "message:Message", "kept:In performance_schema.error_log"), rows)
    a = parse_assertion([(e["ts"], e["msg"]) for e in evs])
    items = [mkv("Events found", len(evs)), mkv("Ring", "0x%x, %d bytes" % (start, size))]
    if vals["log_sink_pfs_buffered_events"] is not None:
        items.append(mkv("Events the server counted as buffered", vals["log_sink_pfs_buffered_events"]))
    if rd_ is None:
        items.append(mabsent("Which events performance_schema still showed", "ring_buffer_read not found: every whole event in the ring is listed"))
    else:
        items.append(mkv("Events still in performance_schema.error_log", kept))
    if a:
        items.append(mkv("Last fatal line", "%s%s" % ("%s:%s " % (a["file"], a["line"]) if a["file"] else "", a["text"])))
        env.fact("assertion", {"file": a["file"], "line": a["line"], "text": a["text"]})
        h = kind_hint(a)
        if h:
            env.fact("kind_hint", h)
    else:
        items.append(mkv("Last fatal line", "none in the ring"))
    env.section_kv("Error log ring", items)
    if evs:
        env.time("lower", miso(evs[-1]["ts"] / 1e6), "newest error-log event in memory (log_sink_pfs_event::m_timestamp, wall clock)")
    env.ok = True


def main():
    env = Env(RID)
    msetup()
    try:
        run(env)
    except Exception as ex:
        env.error("mysql.errorlog: %s" % merr(ex))
    emit(env)


if __name__ == "__main__":
    main()
