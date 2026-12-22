# mongodb.wiredtiger — WiredTiger from a mongod core: cache bytes in use / max / dirty / updates,
# eviction state, the global transaction state (current, oldest and pinned ids, timestamps, checkpoint
# running), the sessions that pin the oldest id, and every connection statistic summed over the
# per-CPU slots (the numbers serverStatus().wiredTiger shows, by field name).
# Run: gdb -q -batch -nx -iex "set debuginfod enabled off" -iex "set auto-load off" \
#        -iex "set debug-file-directory THIN_DIR" -x wiredtiger.py /usr/bin/mongod CORE
# Verified on PSMDB 8.0.40-17 (WiredTiger 11.3, el9 aarch64): cache bytes equal to serverStatus, 305
# non-zero statistics, oldest id 363 pinned by two sessions (lab 04-wiredtiger.py). Cache pressure was
# not exercised; WT field names move between major WT versions (read by name).
# @@LIB@@
# >>> mongodb/_common.py
# MongoDB reader helpers, shared by every mongodb/*.py reader. The readers carry a copy of this block
# between the `# >>> mongodb/_common.py` and `# <<< mongodb/_common.py` lines so each script stays
# stand-alone; app/core_readers/tests/test_d_common_sync.py checks the copies (--fix rewrites them).
# Ported from coredump-lab-2026-12-19/mongodb/scripts/mdbcore.py (run on PSMDB 8.0.40-17, el9 aarch64).
#
# TYPES. Never load the distribution's full mongod debug file (9.9 GB: gdb runs out of memory). Build a
# thin one per build id with _tools/mongodb-thin-debuginfo.py (35 compile units, ~104 MB) and run gdb with
#   -iex "set debug-file-directory DIR" -iex "set index-cache enabled on" -iex "set debuginfod enabled off"
# Types are looked up by name with gdb.lookup_type (gdb's expression parser rejects some MongoDB
# namespaces), atomics are read as raw bytes, and nothing is ever called in the inferior.
import json, re, struct, time, datetime, os
try:
    import gdb
except ImportError:
    gdb = None

_MEM = None            # tests replace this with a fake memory: f(addr, n) -> bytes


def mg_setup():
    for c in ("set print object off", "set pagination off", "set print pretty off"):
        try: gdb.execute(c, to_string=True)
        except Exception: pass


def mem(addr, n):
    if _MEM is not None: return _MEM(int(addr), n)
    return gdb.selected_inferior().read_memory(int(addr), n).tobytes()


def mu64(addr): return struct.unpack("<Q", mem(addr, 8))[0]
def mi32(addr): return struct.unpack("<i", mem(addr, 4))[0]


_TC = {}
VIA = {
    "mongo::CurOp": ("mongo::CurOp::get(mongo::OperationContext*)", "mongo::CurOp::get(mongo::OperationContext const*)", "mongo::CurOp::get(mongo::OperationContext const&)"),
    "mongo::CurOp::CurOpStack": ("mongo::CurOp._stack",),
    "mongo::repl::ReplicationCoordinator": ("mongo::repl::ReplicationCoordinator::get(mongo::ServiceContext*)", "mongo::repl::ReplicationCoordinator::get(mongo::OperationContext*)"),
    "mongo::ResourceCatalog": ("mongo::ResourceCatalog::get()", "mongo::ResourceCatalog::get(mongo::ServiceContext*)"),
}


def T(name, *via):
    """type by name; fallbacks: the return type of a function symbol, or the type of a field of a known type"""
    if name in _TC: return _TC[name]
    via = via or VIA.get(name, ())
    errs = []
    for blk in (None, "main"):
        try:
            t = gdb.lookup_type(name) if blk is None else gdb.lookup_type(name, gdb.lookup_global_symbol("main").symtab.global_block())
            _TC[name] = t; return t
        except Exception as e: errs.append(str(e))
    for v in via:
        try:
            if "(" in v:
                sym = gdb.lookup_global_symbol(v) or gdb.lookup_symbol(v)[0]
                t = sym.type.target()
            else:
                tn, f = v.split(".")
                t = T(tn).strip_typedefs()[f].type
            while t.code in (gdb.TYPE_CODE_PTR, gdb.TYPE_CODE_REF): t = t.target()
            _TC[name] = t; return t
        except Exception as e: errs.append("%s: %s" % (v, e))
    raise gdb.error("type %s not found: %s" % (name, errs[:2]))


def have_types():
    try:
        T("mongo::Client"); T("mongo::OperationContext"); return True
    except Exception:
        return False


def fields(v):
    try: return [f.name for f in v.type.strip_typedefs().fields()]
    except Exception: return []


def atom(v):
    """AtomicWord<T> / std::atomic<T> -> inner value"""
    for _ in range(4):
        names = fields(v) if v.type.strip_typedefs().code in (gdb.TYPE_CODE_STRUCT, gdb.TYPE_CODE_UNION) else []
        if "_value" in names: v = v["_value"]
        elif "_M_i" in names: v = v["_M_i"]
        elif "_M_b" in names: v = v["_M_b"]
        elif "_M_p" in names: v = v["_M_p"]
        elif len(names) == 1: v = v[v.type.strip_typedefs().fields()[0]]
        else: break
    return v


def I(v):
    """integral-ish gdb value (int, enum, bool, atomics) -> int; raw bytes as the last resort"""
    try: return int(v)
    except Exception: pass
    try: return int(atom(v))
    except Exception: pass
    n = min(8, v.type.strip_typedefs().sizeof)
    return int.from_bytes(mem(v.address, n), "little", signed=n == 8)


def B(v): return I(v) != 0


def sstr(v, cap=1 << 16):
    """std::string (libstdc++)"""
    try:
        n = int(v["_M_string_length"])
        if n <= 0: return ""
        return mem(v["_M_dataplus"]["_M_p"], min(n, cap)).decode("utf-8", "replace")
    except Exception as e:
        return "<str? %s>" % e


def uptr(v):
    """std::unique_ptr<T> (one pointer wide) -> T*"""
    tt = v.type.strip_typedefs().template_argument(0)
    return gdb.Value(mu64(v.address)).cast(tt.pointer())


def sptr(v): return v["_M_ptr"]


def dyn(p):
    try:
        if int(p) == 0: return p
        return p.cast(p.dynamic_type)
    except Exception:
        return p


def opt(v):
    """boost::optional<T> -> T or None"""
    if not bool(v["m_initialized"]): return None
    tt = v.type.strip_typedefs().template_argument(0)
    return gdb.Value(int(v["m_storage"].address)).cast(tt.pointer()).dereference()


def vec(v, cap=100000):
    b = v["_M_impl"]["_M_start"]; e = v["_M_impl"]["_M_finish"]
    # _M_start is a typedef (allocator_traits::pointer): its target() is the pointer, 8 bytes
    # (re-test: bind_ips read as 4 empty strings), so the element size comes after stripping it
    pt = b.type.strip_typedefs()
    b = b.cast(pt)
    n = (int(e) - int(b)) // pt.target().sizeof if int(b) else 0
    return [(b + i).dereference() for i in range(max(0, min(n, cap)))]


def ms_iso(ms):
    if not ms or ms <= 0: return ""
    if ms > 41024448000000: return "max"
    return datetime.datetime.fromtimestamp(ms / 1000.0, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def date(v): return ms_iso(int(v["millis"]))
def optime(v): return "(%d,%d) t%d" % (I(v["_timestamp"]["secs"]), I(v["_timestamp"]["i"]), I(v["_term"]))
def hostport(v): return "%s:%d" % (sstr(v["_host"]), int(v["_port"]))


# -- BSON -> python (no bson module; pure)
def bson_doc(buf, pos=0, arr=False):
    n = struct.unpack_from("<i", buf, pos)[0]
    end = pos + n - 1; pos += 4
    res = [] if arr else {}
    while pos < end:
        t = buf[pos]; pos += 1
        z = buf.index(b"\0", pos); k = buf[pos:z].decode("utf-8", "replace"); pos = z + 1
        if t == 0x01: v = struct.unpack_from("<d", buf, pos)[0]; pos += 8
        elif t in (0x02, 0x0D, 0x0E):
            l = struct.unpack_from("<i", buf, pos)[0]; v = buf[pos + 4:pos + 4 + l - 1].decode("utf-8", "replace"); pos += 4 + l
        elif t in (0x03, 0x04):
            l = struct.unpack_from("<i", buf, pos)[0]; v = bson_doc(buf, pos, t == 0x04); pos += l
        elif t == 0x05:
            l = struct.unpack_from("<i", buf, pos)[0]; st = buf[pos + 4]; raw = buf[pos + 5:pos + 5 + l]; pos += 5 + l
            v = {"$uuid": raw.hex()} if st == 4 and l == 16 else {"$binary": raw[:32].hex(), "subType": st, "len": l}
        elif t == 0x07: v = {"$oid": buf[pos:pos + 12].hex()}; pos += 12
        elif t == 0x08: v = bool(buf[pos]); pos += 1
        elif t == 0x09: v = {"$date": ms_iso(struct.unpack_from("<q", buf, pos)[0])}; pos += 8
        elif t == 0x0A: v = None
        elif t == 0x0B:
            z = buf.index(b"\0", pos); a = buf[pos:z].decode(); pos = z + 1
            z = buf.index(b"\0", pos); b = buf[pos:z].decode(); pos = z + 1; v = {"$regex": a, "$options": b}
        elif t == 0x10: v = struct.unpack_from("<i", buf, pos)[0]; pos += 4
        elif t == 0x11:
            i, s = struct.unpack_from("<II", buf, pos); v = {"$timestamp": {"t": s, "i": i}}; pos += 8
        elif t == 0x12: v = struct.unpack_from("<q", buf, pos)[0]; pos += 8
        elif t == 0x13: v = {"$numberDecimal": buf[pos:pos + 16].hex()}; pos += 16
        elif t == 0xFF: v = {"$minKey": 1}
        elif t == 0x7F: v = {"$maxKey": 1}
        else:
            v = "<bson type %#x>" % t
            if arr: res.append(v)
            else: res[k] = v
            break
        if arr: res.append(v)
        else: res[k] = v
    return res


SECRET = re.compile(r"pass(word|wd)?|pwd|secret|key(file)?$|credential|token|saslContinue|payload|storedKey|serverKey", re.I)


def mg_hide(value, label):
    """one secret, masked: "******** (set, N bytes[, ref sN])" through _lib/mask.py's masked() when
    _lib is inlined (in a run by the app the ref is what Reveal answers), else "<masked>" (loaded bare)"""
    mk = globals().get("masked")
    if mk is None:
        return "<masked>"
    if globals().get("dbc_raw") and dbc_raw():
        return value
    if isinstance(value, bool) or value is None:
        value = json.dumps(value)
    elif not isinstance(value, (str, bytes, bytearray)):
        value = str(value)
    return mk(value, label) if value != "" else value


_URL_PW = re.compile(r"(://[^:/@\s\"]+:)([^@/\s\"]+)(@)")


def mg_url(s):
    """a connection string's user:password@ masked (mask_url when _lib is inlined)"""
    if not isinstance(s, str) or "://" not in s or "@" not in s:
        return s
    if globals().get("masked") is None:
        return _URL_PW.sub(lambda m: m.group(1) + "<masked>" + m.group(3), s)
    if globals().get("dbc_raw") and dbc_raw():
        return s
    return _URL_PW.sub(lambda m: m.group(1) + masked(m.group(2), "connection string password") + m.group(3), s)


def mask_bson(o, path="", cmd=None):
    """mask secret-looking BSON keys (values only; documents are walked; BinData under a secret key
    is masked whole) and passwords in connection strings. A masked value's label names the command
    and the field ("createUser pwd") or its path ("security.keyFile")."""
    if isinstance(o, dict):
        if not path and cmd is None and o:
            k0 = next(iter(o)); v0 = o[k0]
            cmd = k0 if isinstance(v0, (str, int, float)) and not isinstance(v0, bool) and not SECRET.search(k0) else ""
        out = {}
        for k, v in o.items():
            p = (path + "." + k) if path else k
            if SECRET.search(k) and not isinstance(v, list) and (not isinstance(v, dict) or "$binary" in v or "$uuid" in v):
                if isinstance(v, dict):
                    v = dict(v)
                    hk = "$binary" if "$binary" in v else "$uuid"
                    v[hk] = mg_hide(v[hk], ((cmd + " ") if cmd and not path else "") + p + " (hex)")
                    out[k] = v
                else:
                    out[k] = mg_hide(v, ((cmd + " ") if cmd and not path else "") + p)
            else:
                out[k] = mask_bson(v, p, cmd)
        return out
    if isinstance(o, list): return [mask_bson(x, path, cmd) for x in o]
    if isinstance(o, str): return mg_url(o)
    return o


LOG_SECRET = re.compile(r'("([A-Za-z_]*(?:pass(?:word|wd)?|pwd|secret|keyFile|credential|token|payload))"\s*:\s*)"((?:[^"\\]|\\.)*)"', re.I)


def mask_log_line(s):
    """a log line's secret-looking JSON string values and connection-string passwords masked"""
    s = LOG_SECRET.sub(lambda m: m.group(1) + '"' + mg_hide(m.group(3), "log " + m.group(2)) + '"', s)
    return mg_url(s)


def bsonobj(v, cap=1 << 20):
    """mongo::BSONObj -> python dict (None when empty), masked"""
    p = int(v["_objdata"])
    if p == 0: return None
    n = mi32(p)
    if n <= 5 or n > cap: return {} if n == 5 else None
    try: return mask_bson(bson_doc(mem(p, n)))
    except Exception as e: return {"<bson decode error>": str(e), "len": n}


def js(o, cap=600):
    s = json.dumps(o, default=str, separators=(",", ":"))
    return s if len(s) <= cap else s[:cap] + "...(%d bytes)" % len(s)


# -- abseil containers (raw walk)
def _common_fields(v, depth=0):
    t = v.type.strip_typedefs()
    if t.code != gdb.TYPE_CODE_STRUCT or depth > 10: return None
    names = [f.name for f in t.fields()]
    if ("control_" in names or "ctrl_" in names) and "capacity_" in names: return v
    for f in t.fields():
        try: s = v.cast(f.type) if f.is_base_class else v[f]
        except Exception: continue
        r = _common_fields(s, depth + 1)
        if r is not None: return r
    if depth == 0: raise gdb.error("no CommonFields in %s" % t)
    return None


def absl_full_slots(ctrl_bytes):
    """indexes of full slots from absl control bytes (full = high bit clear; pure)"""
    return [i for i, c in enumerate(ctrl_bytes) if c < 0x80]


def absl_slots(v, slot_size):
    cf = _common_fields(v)
    names = fields(cf)
    ctrl = int(cf["control_" if "control_" in names else "ctrl_"])
    cap = int(cf["capacity_"])
    if cap == 0 or ctrl == 0 or "slots_" not in names: return
    slots = int(cf["slots_"])
    for i in absl_full_slots(mem(ctrl, cap)):
        yield slots + i * slot_size


def node_set_ptrs(v): return [mu64(mu64(a)) for a in absl_slots(v, 8)]
def node_map_nodes(v): return [mu64(a) for a in absl_slots(v, 8)]


def stdmap(v):
    """std::map / multimap -> [(key value, mapped value)]"""
    res = []
    hdr = v["_M_t"]["_M_impl"]["_M_header"]
    node = hdr["_M_left"]; end = int(hdr.address); n = int(v["_M_t"]["_M_impl"]["_M_node_count"])
    kt = v.type.strip_typedefs().template_argument(0); vt = v.type.strip_typedefs().template_argument(1)
    base = T("std::_Rb_tree_node_base").sizeof
    while int(node) != end and len(res) < n:
        ka = int(node) + base
        k = gdb.Value(ka).cast(kt.pointer()).dereference()
        va = ka + kt.sizeof; va += -va % min(8, max(1, getattr(vt, "alignof", 8)))
        res.append((k, gdb.Value(va).cast(vt.pointer()).dereference()))
        if int(node["_M_right"]):
            node = node["_M_right"]
            while int(node["_M_left"]): node = node["_M_left"]
        else:
            p = node["_M_parent"]
            while int(p) != end and int(node) == int(p["_M_right"]): node = p; p = p["_M_parent"]
            node = p
    return res


# -- decorations: registry gdbRegistry<T> entries {type_info*, offset, ops*, size, align} = 40 bytes
def decorations(obj_ptr, cls):
    reg = ev("'mongo::decorable_detail::gdbRegistry<%s>'" % cls)
    data = mu64(obj_ptr.dereference()["_decorations"]["_data"].address)
    res = {}
    ent = reg.dereference()["_entries"]["_M_impl"]
    b = int(ent["_M_start"]); e_ = int(ent["_M_finish"])
    for a in range(b, e_, 40):
        ti, off = struct.unpack("<Qq", mem(a, 16))
        try: name = mem(mu64(ti + 8), 400).split(b"\0")[0].decode("ascii", "replace")   # type_info: [vptr][const char* __name]
        except Exception: name = "<typeinfo %#x unreadable>" % ti
        res[name] = data + off
    return res


def deco(decos, substr, typename):
    for k, a in decos.items():
        if substr in k:
            return gdb.Value(a).cast(T(typename).pointer())
    return None


def svc():
    return ev("'mongo::(anonymous namespace)::globalServiceContext'")


def nss_bytes(raw, read=None):
    """8.0 NamespaceString / DatabaseName storage (24 bytes {data*, length, footer}) -> 'db.coll' (pure with
    read(addr, n)). Footer flag 2 = inline (size = flag >> 2); byte 0 = db length | 0x80 when a 12-byte
    tenant id follows."""
    flags = raw[23]
    if flags & 2:
        b = raw[:flags >> 2]
    else:
        p, n = struct.unpack_from("<QQ", raw, 0)
        if not p or n <= 0 or n > 512 or read is None: return ""
        b = read(p, n)
    if not b: return ""
    off = 1 + (12 if b[0] & 0x80 else 0)
    return b[off:].decode("utf-8", "replace")


def nss(v):
    try:
        return nss_bytes(mem(v.address, 24), mem)
    except Exception as e:
        try: return sstr(v["_ns"])         # 6.0/7.0 keep a std::string (from the source)
        except Exception: return "<ns? %s>" % e


def now_info():
    """wall-clock now (ms) from the ServiceContext's fast clock source"""
    s = svc(); res = {}
    for nm in ("_fastClockSource", "_preciseClockSource"):
        try:
            p = dyn(uptr(s.dereference()[nm]))
            for f in p.type.target().strip_typedefs().fields():
                try: subf = [x.name for x in f.type.strip_typedefs().fields()]
                except Exception: subf = []
                if "millis" in subf:
                    res[nm] = int(p.dereference()[f]["millis"])
        except Exception:
            pass
    return res


def clients():
    s = svc()
    return [gdb.Value(a).cast(T("mongo::Client").pointer()) for a in node_set_ptrs(s.dereference()["_clients"])]


LOCKMODE = ["NONE", "IS", "IX", "S", "X"]
RTYPE = ["INVALID", "GLOBAL", "TENANT", "DATABASE", "COLLECTION", "METADATA", "DDL_DATABASE", "DDL_COLLECTION", "MUTEX"]
CONFLICT = [0, 1 << 4, (1 << 3) | (1 << 4), (1 << 2) | (1 << 4), (1 << 1) | (1 << 2) | (1 << 3) | (1 << 4)]   # by mode NONE IS IX S X


def resid_h(h):
    return "%s:%d" % (RTYPE[h >> 60] if (h >> 60) < len(RTYPE) else "?", h & ((1 << 60) - 1))


WC_OBJ = "obj:write concern acknowledgement"


def section(env, title, fn):
    try:
        fn(); return True
    except Exception as e:
        env.error("%s: %s" % (title, str(e)[:300])); return False


# what turns types on, in the words of the page (re-test N-10: it was a developer instruction);
# by hand, the kit's README says how to build the reduced file
NO_TYPES = ("needs MongoDB's types: use Read with types on the Cores list (it downloads the debug package once "
            "and builds a reduced debug file); by hand, point gdb at that file's directory with set debug-file-directory")


def mg_run(rid, body, need_types=True):
    env = Env(rid)
    try:
        mg_setup()
        env.fact("engine", "mongodb")
        # whether this run had types: a result read without them is read again once they are there
        # (re-test N-7: mongodb.hang stayed symbols-only after Read with types)
        env.fact("types", have_types())
        if need_types and not have_types():
            env.ok = False; env.error(NO_TYPES); env.fact("needs", "types")
        else:
            body(env)
    except Exception as e:
        env.ok = False
        env.error("%s: %s" % (type(e).__name__, str(e)[:400]))
    emit(env)
    return env


def now_time(env):
    try:
        ni = now_info(); ms = ni.get("_fastClockSource") or ni.get("_preciseClockSource")
        if ms:
            env.time("lower", ms / 1000.0, "ServiceContext fast clock (BackgroundThreadClockSource, refreshed every 10 ms while busy; paused when idle)")
        return ms
    except Exception:
        return None


def version_from_log(lines):
    """PSMDB/MongoDB version from a 'Build Info' log line (pure)"""
    for l in lines:
        if '"Build Info"' in l or '"buildInfo"' in l:
            m = re.search(r'"buildInfo"\s*:\s*\{\s*"version"\s*:\s*"([^"]+)"', l) or re.search(r'"version"\s*:\s*"(\d+\.\d+\.\d+[^"]*)"', l)
            if m: return m.group(1)
    return None


def lsid_from_debuginfo(s):
    """'lsid: 442253d2-cf18-...' -> the uuid (pure)"""
    m = re.search(r"lsid:\s*([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})", s or "")
    return m.group(1) if m else None
# <<< mongodb/_common.py

RID = "mongodb.wiredtiger"
WANT = re.compile(r"^(cache_bytes_inuse|cache_bytes_max|cache_bytes_dirty|cache_bytes_updates|cache_pages_inuse|cache_pages_dirty|cache_eviction_app|"
                  r"cache_eviction_app_dirty|cache_eviction_slow|cache_eviction_walk$|cache_eviction_state|cache_eviction_aggressive_set|cache_read$|cache_write$|"
                  r"cache_bytes_read|cache_bytes_write|txn_begin|txn_commit|txn_rollback|txn_checkpoint_running|txn_checkpoint$|checkpoint_time_recent|"
                  r"checkpoint_time_max|txn_pinned_range|txn_pinned_checkpoint_range|txn_pinned_timestamp|log_bytes_written|log_sync$|session_open|"
                  r"cursor_open_count|dh_conn_handle_count|file_open|thread_evict_active|cache_eviction_blocked|application_cache_time|application_evict_time)")


def wcs(p, n=256):
    try: return p.string(length=n).split("\0")[0] if int(p) else ""
    except Exception:
        try: return p.string()
        except Exception as e: return "<%s>" % e


def g(v, *names):
    for n in names:
        try: return int(atom(v[n]))
        except Exception: pass
    return None


def sum_slots(slot_bytes, nf):
    """per-slot int64 arrays (bytes each) -> per-field totals (pure)"""
    tot = [0] * nf
    for b in slot_bytes:
        vals = struct.unpack("<%dq" % nf, b[:nf * 8])
        for j in range(nf): tot[j] += vals[j]
    return tot


def wt_ts_text(name, v):
    """a WiredTiger timestamp (MongoDB packs (secs << 32) | inc) as "(secs,inc) <UTC>"; other
    values as they are (pure)"""
    if not isinstance(v, int) or "timestamp" not in name or v <= 0 or v >> 32 == 0:
        return v
    secs, inc = v >> 32, v & 0xffffffff
    if not 946684800 <= secs < 4102444800:
        return v
    return "(%d,%d) %s" % (secs, inc, datetime.datetime.fromtimestamp(secs, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"))


def body(env):
    now_time(env)
    conn = ev("__wt_process")["connqh"]["tqh_first"]
    cv = conn.dereference(); cf = fields(cv)
    cache = cv["cache"].dereference(); chf = fields(cache)
    kv = [("home", wcs(cv["home"])), ("cache size (max)", g(cv, "cache_size"))]
    for n in ("bytes_inmem", "bytes_dirty_intl", "bytes_dirty_leaf", "bytes_updates", "bytes_internal", "bytes_evict", "pages_inmem", "pages_evicted",
              "bytes_hs", "eviction_trigger", "eviction_target", "eviction_dirty_trigger", "eviction_dirty_target", "eviction_updates_trigger", "flags"):
        if n in chf: kv.append(("cache." + n, g(cache, n)))
    if "evict" in cf:
        evp = cv["evict"]; evv = evp.dereference() if evp.type.code == gdb.TYPE_CODE_PTR else evp
        for n in fields(evv):
            try:
                val = atom(evv[n])
                if val.type.strip_typedefs().code in (gdb.TYPE_CODE_INT, gdb.TYPE_CODE_BOOL, gdb.TYPE_CODE_ENUM): kv.append(("evict." + n, str(val)))
            except Exception: pass
    for n in cf:
        if n.startswith("ckpt"):
            try:
                val = atom(cv[n])
                if val.type.strip_typedefs().code in (gdb.TYPE_CODE_INT, gdb.TYPE_CODE_BOOL, gdb.TYPE_CODE_ENUM): kv.append(("conn." + n, str(val)))
            except Exception: pass
    env.section_kv("WiredTiger: cache, eviction, checkpoint", kv)
    tg = cv["txn_global"]; tf = fields(tg)
    tkv = [(n, wt_ts_text(n, g(tg, n))) for n in tf if n != "txn_shared_list" and g(tg, n) is not None]
    env.section_kv("WiredTiger: global transaction state", tkv)
    oldest = g(tg, "oldest_id")

    def sessions():
        if "session_array" in cf:
            sa = cv["session_array"]; cnt = g(sa, "cnt"); base = sa["__array"]
        else:
            cnt = g(cv, "session_cnt"); base = cv["sessions"]
        tsl = tg["txn_shared_list"]; rows = []; pins = []
        for i in range(cnt or 0):
            s = (base + i).dereference()
            if not g(s, "active"): continue
            ts = (tsl + i).dereference(); dh = s["dhandle"]
            tid, pid_ = g(ts, "id"), g(ts, "pinned_id")
            if not (tid or pid_): continue
            r = {"slot": i, "id": g(s, "id"), "name": wcs(s["name"]), "lastop": wcs(s["lastop"]), "dhandle": wcs(dh["name"]) if int(dh) else "",
                 "txn_id": tid, "pinned_id": pid_, "pins_oldest": bool(pid_ and pid_ == oldest)}
            rows.append(r)
            if r["pins_oldest"]: pins.append(r)
        env.section_table("WiredTiger: sessions with a transaction or a pinned id", [("slot", "Slot"), ("id", "Id"), ("name", "Name"), ("lastop", "Last op"),
                          ("dhandle", "Data handle"), ("txn_id", "Txn id"), ("pinned_id", "Pinned id"), ("pins_oldest", "Pins oldest")], rows)
        env.fact("mongodb_wt", {"oldest_id": oldest, "pinned_by_sessions": [p["slot"] for p in pins]})
    section(env, "sessions", sessions)

    def stats():
        st = cv["stats"]; nslots = st.type.range()[1] + 1 if st.type.code == gdb.TYPE_CODE_ARRAY else 23
        ft = st[0].dereference().type.strip_typedefs().fields(); nf = len(ft)
        tot = sum_slots([mem(st[i], nf * 8) for i in range(nslots)], nf)
        rows = [{"stat": f.name, "value": tot[j]} for j, f in enumerate(ft) if WANT.search(f.name)]
        env.section_table("WiredTiger: connection statistics (selected; %d fields, %d non-zero)" % (nf, sum(1 for x in tot if x)), [("stat", "Statistic"), ("value", "Value")], rows)
    section(env, "statistics", stats)
    env.note("The link from a WT session to the MongoDB session (lsid) goes through the RecoveryUnit and is not read: the pinning session is matched by its transaction id.")


if __name__ == "__main__":
    mg_run(RID, body)
