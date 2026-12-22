# mysql.rowlocks -- InnoDB transactions and row locks out of a mysqld core: every transaction (state,
# start, isolation, rows modified, tables locked, read view, undo, XA xid, session), every record
# lock each one holds or waits for (table, index, mode, space/page/heap_no), the queue of every
# record that has a waiter in queue order, every locked record with its holders (capped at
# REC_LOCK_CAP records, the rest counted), the wait start (trx->lock.wait_started, wall clock), and
# the read views with the oldest one (who keeps purge from advancing). A PREPARED XA transaction
# with no session is its own graph node "trx:<id>": nothing but XA COMMIT/ROLLBACK frees it.
# The locked rows' key values are NOT in a core taken with innodb_buffer_pool_in_core_file=OFF.
# Ported from coredump-lab-2026-12-19/mysql/scripts/02-rowlocks.py (run and matched on PS 8.4.13).
# Run: gdb -q -batch -nx -ex 'set pagination off' -x rowlocks.py /usr/sbin/mysqld core.PID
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

RID = "mysql.rowlocks"

# lock0lock.h type_mode bits
LOCK_MODES = {0: "IS", 1: "IX", 2: "S", 3: "X", 4: "AUTO_INC", 5: "NONE"}
LOCK_TABLE, LOCK_REC, LOCK_WAIT = 16, 32, 256
LOCK_GAP, LOCK_REC_NOT_GAP, LOCK_INSERT_INTENTION = 512, 1024, 2048
LOCK_PREDICATE, LOCK_PRDT_PAGE = 8192, 16384
# lock_compatibility_matrix[mode][mode2]: IS IX S X AI
_COMPAT = [[1, 1, 1, 0, 1], [1, 1, 0, 0, 1], [1, 0, 1, 0, 0], [0, 0, 0, 0, 0], [1, 1, 0, 0, 0]]


# ---- pure (unit-tested) ----
def lock_mode_str(tm):
    """type_mode -> the LOCK_MODE text performance_schema.data_locks shows ('X,REC_NOT_GAP', 'S,GAP',
    'X' for a next-key lock, 'IX' for a table lock)"""
    s = LOCK_MODES.get(tm & 0xF, str(tm & 0xF))
    if tm & LOCK_REC:
        if tm & LOCK_GAP: s += ",GAP"
        if tm & LOCK_REC_NOT_GAP: s += ",REC_NOT_GAP"
        if tm & LOCK_INSERT_INTENTION: s += ",INSERT_INTENTION"
        if tm & LOCK_PREDICATE: s += ",PREDICATE"
        if tm & LOCK_PRDT_PAGE: s += ",PRDT_PAGE"
    return s


def lock_kind(tm):
    return "TABLE" if tm & LOCK_TABLE else ("RECORD" if tm & LOCK_REC else "?")


def mode_compatible(m1, m2):
    if m1 > 4 or m2 > 4:
        return True
    return bool(_COMPAT[m1][m2])


def rec_has_to_wait(tm, tm2, on_supremum=False):
    """lock_rec_has_to_wait(): must a record lock request type_mode `tm` wait for another trx's lock
    `tm2` on the same record?"""
    if mode_compatible(tm & 0xF, tm2 & 0xF):
        return False
    if (on_supremum or tm & LOCK_GAP) and not tm & LOCK_INSERT_INTENTION:
        return False          # a gap lock request need not wait for anything
    if not tm & LOCK_INSERT_INTENTION and tm2 & LOCK_GAP:
        return False          # a record lock need not wait for a gap lock
    if tm & LOCK_GAP and tm2 & LOCK_REC_NOT_GAP:
        return False          # a gap lock need not wait for a record-only lock
    if tm2 & LOCK_INSERT_INTENTION:
        return False          # nothing waits for an insert intention lock
    return True


# a record lock's bitmap has one bit per heap_no of its page: 64 KB pages hold at most ~8200
# records, so an n_bits far past that is a torn or freed lock_t, not a bitmap to decode
MAX_N_BITS = 1 << 16
REC_LOCK_CAP = 2000         # records listed in "Record locks held"; the rest are counted only


def heaps_of(bitmap, n_bits):
    """lock_rec_get_nth_bit(): the heap_nos whose bit is set in a record lock's bitmap (bit i is
    byte i/8, bit i%8). Only the bytes there are decoded; a bitmap shorter than n_bits is not an error."""
    n = min(max(n_bits or 0, 0), len(bitmap) * 8)
    return [i for i in range(n) if bitmap[i >> 3] & (1 << (i & 7))]


def bitmap_bytes(n_bits):
    """how many bytes follow the lock_t for n_bits, or None when n_bits is not plausible"""
    if n_bits is None or n_bits < 0 or n_bits > MAX_N_BITS:
        return None
    return (n_bits + 7) // 8


def rec_text(table, index, key):
    """how a record is named in both record tables (the Locks tab matches on it)"""
    return "%s.%s space %s page %s heap %s" % ((table, index) + tuple(key))


def records_of(locks):
    """lock dicts (tm, space, page, heaps, ...) -> {(space, page, heap_no): [the record locks on it]}"""
    recs = {}
    for li in locks:
        if li.get("tm") is not None and li["tm"] & LOCK_REC:
            for h in li.get("heaps") or ():
                recs.setdefault((li.get("space"), li.get("page"), h), []).append(li)
    return recs


def _keysort(k):
    return tuple((0, x) if isinstance(x, int) else (1, str(x)) for x in k)


def capped_records(recs, cap=REC_LOCK_CAP):
    """-> (keys to list, how many more are not listed): records with a waiter first (their queues
    are what the waits are about), then by space, page, heap_no; at most cap"""
    keys = sorted(recs, key=lambda k: (not any((li["tm"] or 0) & LOCK_WAIT for li in recs[k]), _keysort(k)))
    cap = max(0, cap)
    return keys[:cap], max(0, len(keys) - cap)


def held_rows(recs, keys, tname, order=None):
    """one row per lock on each record of keys: record, trx, mode, status, note. order: key -> the
    locks in queue order (records with a waiter), else the locks as the transactions list them."""
    out = []
    for key in keys:
        lst = (order or {}).get(key) or recs[key]
        for li in lst:
            note = ""
            if key[2] == 1:
                note = "supremum: the gap after the page's last record"
            elif (li["tm"] or 0) & LOCK_GAP and not (li["tm"] or 0) & LOCK_INSERT_INTENTION:
                note = "gap before the record only"
            out.append({"record": rec_text(li.get("table", "?"), li.get("index", "?"), key), "trx": tname(li["trx"]),
                        "mode": lock_mode_str(li["tm"]), "status": "WAITING" if li["tm"] & LOCK_WAIT else "GRANTED",
                        "note": note})
    return out


def records_summary(total, listed, more, cap=REC_LOCK_CAP):
    """the "Locked records" value and the record_locks fact"""
    text = "%d" % total
    if more:
        text = "%d (the first %d listed, %d more not listed)" % (total, listed, more)
    return text, {"records": total, "listed": listed, "not_listed": more, "cap": cap}


def queue_order(addrs, nxt):
    """addrs: the locks on one record; nxt: addr -> the next of these locks along the lock_sys hash
    chain (0 if none). -> addrs in queue order, or None if the chain does not give one order"""
    addrs = list(addrs)
    targets = set(v for v in nxt.values() if v)
    heads = [a for a in addrs if a not in targets]
    if len(heads) != 1:
        return None
    out = []; a = heads[0]; seen = set()
    while a and a not in seen:
        seen.add(a); out.append(a); a = nxt.get(a, 0)
    return out if len(out) == len(addrs) else None


def xid_text(fmt, gtrid, bqual):
    """an XID as XA RECOVER would show it; the server's own binlog 2PC xids are named as such"""
    def one(b):
        b = bytes(b)
        if all(32 <= c < 127 for c in b):
            return "'%s'" % b.decode("ascii")
        return "0x" + b.hex()
    g = bytes(gtrid)
    if g.startswith(b"MySQLXid"):
        return "internal binlog XA (MySQLXid, server id %d)" % struct.unpack_from("<I", g, 8)[0] if len(g) >= 12 else "internal binlog XA (MySQLXid)"
    return "formatID=%s gtrid=%s bqual=%s" % (fmt, one(g), one(bqual))


def queue_blockers(queue):
    """queue: [(trx, type_mode, heap_no)] in queue order for one record ->
    {waiting trx: [blocking trx, ...]} from every earlier conflicting lock (granted or waiting)"""
    out = {}
    for i, (t, tm, heap) in enumerate(queue):
        if not tm & LOCK_WAIT:
            continue
        bl = []
        for t2, tm2, _h in queue[:i]:
            if t2 != t and rec_has_to_wait(tm, tm2, on_supremum=(heap == 1)) and t2 not in bl:
                bl.append(t2)
        out[t] = bl
    return out


# ---- reading ----
def run(env):
    if not mcheck(env):
        return
    try:
        LT = gdb.lookup_type("ib_lock_t")       # lock0types.h: #define lock_t ib_lock_t
    except Exception:
        try:
            LT = gdb.lookup_type("lock_t")
        except Exception as ex:
            env.ok = False
            env.error("needs debuginfo: %s" % merr(ex))
            return
    LTp = LT.pointer()
    try:
        tsys = mev("trx_sys")
    except Exception as ex:
        env.ok = False
        env.error("trx_sys: %s" % merr(ex))
        return
    thds = mthds(env)
    trxs = {}
    for lst, node in (("rw_trx_list", "trx_list"), ("mysql_trx_list", "mysql_trx_list")):
        try:
            for t in mutlist(fld(tsys, lst), node):
                trxs.setdefault(int(t), t)
        except Exception as ex:
            env.error("trx_sys->%s: %s" % (lst, merr(ex)))

    def tabname(tbl):
        try:
            return cstr(fld(tbl, "name")["m_name"], 200)
        except Exception as ex:
            return "?(%s)" % merr(ex, 40)

    def lock_info(lk):
        tm = mint(fld(lk, "type_mode"))
        r = {"addr": int(lk), "tm": tm, "trx": int(fld(lk, "trx"))}
        if tm & LOCK_REC:
            idx = fld(lk, "index")
            r["index"] = cstr(fld(idx, "name")["m_name"], 100)
            r["table"] = tabname(fld(idx, "table"))
            rl = fld(lk, "rec_lock")
            try:
                r["space"] = mint(rl["page_id"]["m_space"]); r["page"] = mint(rl["page_id"]["m_page_no"])
            except Exception:
                r["space"] = mint(rl["space"]); r["page"] = mint(rl["page_no"])
            nb = mint(rl["n_bits"]) or 0
            nbytes = bitmap_bytes(nb)
            if nbytes is None:
                raise ValueError("record lock n_bits %s is not plausible" % nb)
            r["heaps"] = heaps_of(mrd(int(lk) + LT.sizeof, nbytes), nb) if nbytes else []
        else:
            r["table"] = tabname(fld(lk, "tab_lock")["table"])
        return r

    # Every lock of every transaction (trx->lock.trx_locks): the granted ones too, so a transaction
    # that holds row locks nobody waits for still shows them. One unreadable lock is skipped and
    # counted; the walk goes on along the list.
    alllocks = []; bytrx = {}; lerrs = MErrs(); nbad = 0
    for a, t in trxs.items():
        try:
            for lk in mutlist(fld(t, "lock")["trx_locks"], "trx_locks"):
                try:
                    li = lock_info(lk)
                except Exception as ex:
                    lerrs.add("lock_t", "lock@0x%x of trx@0x%x" % (mint(lk) or 0, a), ex); nbad += 1
                    continue
                alllocks.append(li); bytrx.setdefault(a, []).append(li)
        except Exception as ex:
            env.error("locks of trx@0x%x: %s" % (a, merr(ex)))
    lerrs.flush(env)

    info = {}       # trx addr -> facts
    for a, t in trxs.items():
        d = {"addr": a}
        try: d["id"] = mint(fld(t, "id"))
        except Exception: d["id"] = None
        try: d["state"] = str(matom(fld(t, "state"))).split("::")[-1].replace("TRX_STATE_", "")
        except Exception: d["state"] = "?"
        try: d["start"] = mns(mraw64(fld(t, "start_time")))
        except Exception: d["start"] = None
        try: d["iso"] = str(fld(t, "isolation_level")).split("::")[-1]
        except Exception: d["iso"] = ""
        try: d["undo_no"] = mint(fld(t, "undo_no"))
        except Exception: d["undo_no"] = None
        try:
            thd = fld(t, "mysql_thd")
            d["sess"] = msess(thd) if mint(thd) else None
        except Exception:
            d["sess"] = None
        d["xid"] = ""
        if d["state"] == "PREPARED":
            try:
                x = fld(t, "xid")
                xp = x if x.type.strip_typedefs().code == gdb.TYPE_CODE_PTR else x.address
                g = mint(fld(xp, "gtrid_length")) or 0; b = mint(fld(xp, "bqual_length")) or 0
                raw = mrd(int(fld(xp, "data").address), g + b) if g + b > 0 else b""
                d["xid"] = xid_text(mint(fld(xp, "formatID")), raw[:g], raw[g:])
            except Exception as ex:
                d["xid"] = "?(%s)" % merr(ex, 60)
        try:
            op = fld(t, "op_info"); d["op"] = cstr(op, 80) if mint(op) else ""
        except Exception: d["op"] = ""
        tl = fld(t, "lock")
        try: d["wait_lock"] = mint(matom(tl["wait_lock"])) or 0
        except Exception: d["wait_lock"] = 0
        try: d["blocking"] = mint(matom(tl["blocking_trx"])) or 0
        except Exception: d["blocking"] = 0
        try: d["wait_started"] = mns(mraw64(tl["wait_started"])) if d["wait_lock"] else None
        except Exception: d["wait_started"] = None
        try: d["rv"] = mint(fld(t, "read_view")) or 0
        except Exception: d["rv"] = 0
        try:
            rs = fld(t, "rsegs")["m_redo"]; u = []
            for nm in ("insert_undo", "update_undo"):
                p = rs[nm]
                if mint(p):
                    u.append("%s %s pages" % (nm.split("_")[0], mint(fld(p, "size"))))
            d["undo"] = ", ".join(u)
        except Exception: d["undo"] = ""
        info[a] = d

    extra = [(d["wait_started"], "newest row-lock wait start (trx->lock.wait_started, wall clock)") for d in info.values() if d["wait_started"]]
    now = mnow(env, thds, extra=[max(extra)] if extra else [])

    def tname_(a):
        d = info.get(a)
        if d is None:
            return "trx@0x%x" % a
        idt = d["id"] if d["id"] else "RO@0x%x" % a
        return "trx %s (conn %s)" % (idt, d["sess"]["id"]) if d["sess"] else "trx %s (no session)" % idt

    def node_of(a):
        d = info.get(a)
        if d is not None and d["sess"]:
            return msession_node(env, d["sess"])
        idt = (d["id"] if d and d["id"] else "RO@0x%x" % a)
        nid = "trx:%s" % idt
        sub = "no session"
        if d is not None and d["state"] == "PREPARED":
            sub = "XA PREPARED %s, no session: only XA COMMIT/ROLLBACK frees it" % d["xid"]
        elif d is not None:
            sub = "%s, no session" % d["state"]
        env.node(nid, "trx", "trx %s" % idt, sub=sub)
        return nid

    # record queues with a waiter
    recs = records_of(alllocks)
    qrows = []; waitq = {}
    for key, lst in sorted(recs.items(), key=lambda kv_: _keysort(kv_[0])):
        if not any(li["tm"] & LOCK_WAIT for li in lst):
            continue
        heads = set(li["addr"] for li in lst)
        nxt = {}
        order = None
        try:
            for li in lst:
                n = mint(fld(gdb.Value(li["addr"]).cast(LTp), "hash")); hops = 0
                while n and n not in heads and hops < 100000:
                    n = mint(fld(gdb.Value(n).cast(LTp), "hash")); hops += 1
                nxt[li["addr"]] = n if n in heads else 0
            order = queue_order(heads, nxt)
        except Exception as ex:
            env.error("queue order of space %s page %s heap %s: %s" % (key + (merr(ex),)))
        if order:
            pos = dict((a, i) for i, a in enumerate(order))
            lst = sorted(lst, key=lambda li: pos[li["addr"]])
        else:
            env.note("record space %s page %s heap %s: queue order not found on the hash chain; locks listed by transaction" % key)
        waitq[key] = (lst, bool(order))
        for i, li in enumerate(lst):
            qrows.append({"record": rec_text(li["table"], li["index"], key),
                          "pos": (i + 1) if order else None, "trx": tname_(li["trx"]),
                          "mode": lock_mode_str(li["tm"]), "status": "WAITING" if li["tm"] & LOCK_WAIT else "GRANTED"})

    wrows = []
    for a, d in info.items():
        if not d["wait_lock"]:
            continue
        try:
            wl = lock_info(gdb.Value(d["wait_lock"]).cast(LTp))
        except Exception as ex:
            env.error("wait lock of %s: %s" % (tname_(a), merr(ex))); continue
        frm = node_of(a)
        since = msince(now, d["wait_started"])
        blockers = []
        if d["blocking"]:
            blockers.append((d["blocking"], "trx->lock.blocking_trx"))
        if wl["tm"] & LOCK_REC:
            for h in wl.get("heaps", []):
                key = (wl["space"], wl["page"], h)
                if key in waitq:
                    lst, ordered = waitq[key]
                    if ordered:
                        q = [(li["trx"], li["tm"], h) for li in lst]
                        for b in queue_blockers(q).get(a, []):
                            if b not in [x[0] for x in blockers]:
                                blockers.append((b, "earlier conflicting lock in the record's queue (inferred)"))
            obj = "%s %s on %s.%s (space %s page %s heap %s)" % ("row lock", lock_mode_str(wl["tm"]), wl["table"], wl["index"], wl["space"], wl["page"], ",".join(str(x) for x in wl.get("heaps", [])))
        else:
            obj = "table lock %s on %s" % (lock_mode_str(wl["tm"]), wl["table"])
        for b, how in blockers:
            env.edge(frm, node_of(b), "row lock" if wl["tm"] & LOCK_REC else "table lock",
                     object="%s; %s" % (obj, how), since_s=since, evidence=RID)
        wrows.append({"waiter": tname_(a), "wants": lock_mode_str(wl["tm"]), "kind": lock_kind(wl["tm"]),
                      "table": wl["table"], "index": wl.get("index", ""),
                      "record": "space %s page %s heap %s" % (wl.get("space"), wl.get("page"), ",".join(str(x) for x in wl.get("heaps", []))) if wl["tm"] & LOCK_REC else "",
                      "since": miso(d["wait_started"]), "blocking_trx": tname_(d["blocking"]) if d["blocking"] else "-",
                      "all_blockers": ", ".join(tname_(b) for b, _h in blockers),
                      "query": d["sess"]["query"][:200] if d["sess"] else ""})
    env.section_table("Row lock waits", mcols("waiter:Waiting transaction", "wants:Wants", "kind:Lock", "table:Table",
                                              "index:Index", "record:Record", "since:Waiting since",
                                              "blocking_trx:Blocked by (blocking_trx)", "all_blockers:All blockers (queue)",
                                              "query:Query"), wrows)
    env.section_table("Record lock queues (records with a waiter)", mcols("record:Record", "pos:Queue #", "trx:Transaction",
                                                                          "mode:Mode", "status:Status"), qrows)
    # every locked record, granted or not, capped: one row per lock on each record
    keys, more = capped_records(recs, REC_LOCK_CAP)
    hrows = held_rows(recs, keys, tname_, order=dict((k, v[0]) for k, v in waitq.items()))
    env.section_table("Record locks held (every locked record)", mcols("record:Record", "trx:Transaction", "mode:Mode",
                                                                       "status:Status", "note:Note"), hrows)
    rtext, rfact = records_summary(len(recs), len(keys), more, REC_LOCK_CAP)
    if nbad:
        rfact["unreadable_locks"] = nbad
    env.fact("record_locks", rfact)
    if more:
        env.note("%d locked records: the first %d are listed (records with a waiter first), %d more not listed"
                 % (len(recs), len(keys), more))
    # capped: what is listed was read, the rest is counted; an unreadable lock_t leaves the list short
    env.field("record_locks", "inferred" if nbad else "read",
              "; ".join(x for x in ("%d more locked records not listed (cap %d records)" % (more, REC_LOCK_CAP) if more else "",
                                    "%d lock_t not readable: their records are missing" % nbad if nbad else "") if x) or None)
    env.field("lock_data", "absent", "the locked rows' key values live in buffer pool pages, which a core taken "
              "with innodb_buffer_pool_in_core_file=OFF does not hold; space/page/heap_no identify the record")
    env.field("blockers", "read", "trx->lock.blocking_trx is the one blocker InnoDB keeps; the others are "
              "inferred from the record's queue order (lock_t::hash chain) and lock_rec_has_to_wait()")

    # transactions
    trows = []
    for a, d in sorted(info.items(), key=lambda kv_: kv_[1]["start"] or 0):
        if d["state"] == "NOT_STARTED":
            continue
        tabs = ["%s(%s)" % (li["table"], LOCK_MODES.get(li["tm"] & 0xF)) for li in bytrx.get(a, []) if li["tm"] & LOCK_TABLE]
        nrec = sum(1 for li in bytrx.get(a, []) if li["tm"] & LOCK_REC)
        nrows = len(records_of(bytrx.get(a, [])))      # distinct records, granted or wanted
        trows.append({"trx": d["id"] if d["id"] else "RO@0x%x" % a, "session": ("conn %s" % d["sess"]["id"]) if d["sess"] else "none",
                      "state": d["state"] + (" LOCK WAIT" if d["wait_lock"] else ""), "started": miso(d["start"]),
                      "iso": d["iso"], "rows_modified": d["undo_no"], "rec_locks": nrec, "records": nrows, "tables": ", ".join(tabs),
                      "xid": d["xid"], "undo": d["undo"], "op": d["op"],
                      "query": d["sess"]["query"][:200] if d["sess"] else ""})
        if d["state"] == "PREPARED" and not d["sess"]:
            node_of(a)
    env.section_table("Transactions", mcols("trx:Trx id", "session:Session", "state:State", "started:Started", "iso:Isolation",
                                            "rows_modified:Rows modified", "rec_locks:Record locks (lock_t)", "records:Locked records", "tables:Tables locked",
                                            "xid:XA xid", "undo:Undo", "op:Operation", "query:Query"), trows)
    orphans = [d for d in info.values() if d["state"] == "PREPARED" and not d["sess"]]

    # read views
    views = []
    try:
        for v in mutlist(fld(fld(tsys, "mvcc"), "m_views"), "m_view_list"):
            views.append(v)
    except Exception as ex:
        env.error("trx_sys->mvcc->m_views: %s" % merr(ex))
    owner = dict((d["rv"], a) for a, d in info.items() if d["rv"])
    vrows = []; open_views = []
    for v in views:
        try:
            if mint(fld(v, "m_closed")):
                continue
            ids = fld(v, "m_ids"); n = mint(ids["m_size"]) or 0; p = mint(ids["m_ptr"])
            idl = [mu64(p + 8 * i) for i in range(min(n, 32))] if p else []
            row = {"view": "0x%x" % int(v), "owner": tname_(owner[int(v)]) if int(v) in owner else "?",
                   "up_limit_id": mint(fld(v, "m_up_limit_id")), "low_limit_id": mint(fld(v, "m_low_limit_id")),
                   "low_limit_no": mint(fld(v, "m_low_limit_no")), "active_ids": ", ".join(str(x) for x in idl) + (" ..." if n > 32 else "")}
            vrows.append(row); open_views.append((v, row))
        except Exception as ex:
            env.error("read view 0x%x: %s" % (int(v), merr(ex)))
    env.section_table("Read views (oldest last)", mcols("view:View", "owner:Owner", "up_limit_id:Sees trx below",
                                                        "low_limit_id:Does not see from", "low_limit_no:Purge limit (trx no)",
                                                        "active_ids:Active at creation"), vrows)
    items = []
    try:
        hl = mint(matom(fld(tsys, "rseg_history_len")))
        items.append(mkv("History list length", hl))
    except Exception as ex:
        hl = None; items.append(mabsent("History list length", merr(ex)))
    try: items.append(mkv("Next trx id", mint(matom(fld(tsys, "next_trx_id_or_no")))))
    except Exception as ex: items.append(mabsent("Next trx id", merr(ex)))
    items.append(mkv("Transactions", len(trows)))
    items.append(mkv("Locks", len(alllocks)))
    items.append(mkv("Locked records", rtext, "inferred" if nbad else "read",
                     ("the first %d are in Record locks held" % len(keys) if more else "") +
                     ("; %d lock_t not readable" % nbad if nbad else "") or None))
    items.append(mkv("Transactions waiting for a lock", len(wrows)))
    items.append(mkv("PREPARED XA transactions without a session", len(orphans)))
    purge_holder = None
    if open_views:
        v, row = open_views[-1]
        items.append(mkv("Oldest read view (purge cannot pass it)", "%s, purge limit trx no %s" % (row["owner"], row["low_limit_no"])))
        if int(v) in owner:
            purge_holder = node_of(owner[int(v)])
    else:
        items.append(mkv("Oldest read view", "none open"))
    items.append(mabsent("Locked rows' key values (LOCK_DATA)", "buffer pool pages are not in the core (innodb_buffer_pool_in_core_file=OFF)"))
    env.section_kv("InnoDB transactions", items)
    env.fact("innodb", {"history_list_length": hl, "purge_view_holder": purge_holder,
                        "lock_waits": len(wrows), "xa_prepared_without_session": [("trx:%s" % d["id"]) for d in orphans]})


def main():
    env = Env(RID)
    msetup()
    try:
        run(env)
    except Exception as ex:
        env.error("mysql.rowlocks: %s" % merr(ex))
    emit(env)


if __name__ == "__main__":
    main()
