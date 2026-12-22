# mongodb.config — the configuration in effect from a mongod core: the parsed options document
# (getCmdLineOpts.parsed), argv, serverGlobalParams / storageGlobalParams / wiredTigerGlobalOptions,
# the feature compatibility version, and the build version. keyFile and other secrets masked by name.
# Run: gdb -q -batch -nx -iex "set debuginfod enabled off" -iex "set auto-load off" \
#        -iex "set debug-file-directory THIN_DIR" -x config.py /usr/bin/mongod CORE
# Verified on PSMDB 8.0.40-17 (el9 aarch64): parsed options equal to getCmdLineOpts (lab 06-config.py).
# The server-parameter catalogue (getParameter:'*') is not read.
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

RID = "mongodb.config"
PSMDB_VERSION = re.compile(rb"\x00(\d{1,2}\.\d{1,2}\.\d{1,3}-\d{1,3})\x00")


def rodata_versions(path, chunk=8 << 20):
    """PSMDB-style 'X.Y.Z-N' literals in the binary's .rodata, read in chunks (no whole-file read)"""
    found = set()
    with open(path, "rb") as f:
        eh = f.read(64)
        if eh[:4] != b"\x7fELF" or eh[4] != 2: return []
        shoff, = struct.unpack_from("<Q", eh, 0x28); shentsize, shnum, shstrndx = struct.unpack_from("<HHH", eh, 0x3A)
        f.seek(shoff); sh = f.read(shentsize * shnum)
        ent = [struct.unpack_from("<IIQQQQIIQQ", sh, i * shentsize) for i in range(shnum)]
        f.seek(ent[shstrndx][4]); strtab = f.read(ent[shstrndx][5])
        for e in ent:
            if strtab[e[0]:strtab.index(b"\0", e[0])] != b".rodata" or e[1] == 8: continue
            pos, end, tail = e[4], e[4] + e[5], b""
            while pos < end:
                f.seek(pos); b = tail + f.read(min(chunk, end - pos)); pos += chunk
                for m in PSMDB_VERSION.finditer(b): found.add(m.group(1).decode())
                tail = b[-32:]
    return sorted(found, key=lambda v: [int(x) for x in re.split(r"[.-]", v)], reverse=True)


def checked_str(s):
    """a string read from the core, or gdb.error when the read failed (MongoDB test: bind_ips held
    "<str? There is no member … _M_string_length.>" with state read)"""
    if isinstance(s, str) and s.startswith("<str?"):
        raise gdb.error(s.strip("<>"))
    return s


def leaf_fields(v, prefix="", depth=0):
    """[(name, text)] of a struct's scalar members, through base classes and nested structs"""
    out = []
    t = v.type.strip_typedefs()
    if t.code != gdb.TYPE_CODE_STRUCT or depth > 3:
        return out
    for f in t.fields():
        if getattr(f, "artificial", False) or (f.name or "").startswith("_vptr"): continue
        try:
            x = v[f] if f.is_base_class else v[f.name]
        except Exception:
            continue
        nm = (prefix + "." if prefix and not f.is_base_class else prefix) + ("" if f.is_base_class else (f.name or ""))
        s = None
        try: s = simple(x)
        except Exception: s = None
        if s is not None and s != "":
            out.append((nm, s))
        else:
            out.extend(leaf_fields(x, nm, depth + 1))
    return out


def simple(v):
    t = v.type.strip_typedefs(); c = t.code
    if c in (gdb.TYPE_CODE_INT, gdb.TYPE_CODE_BOOL, gdb.TYPE_CODE_FLT, gdb.TYPE_CODE_ENUM, gdb.TYPE_CODE_CHAR): return str(v)
    n = re.sub(r"^(class|struct|union) ", "", t.name or str(t))
    try:
        if c == gdb.TYPE_CODE_STRUCT and "_M_string_length" in [f.name for f in t.fields()]: return sstr(v, 300)
    except Exception: pass
    # a vector of strings first: its type name holds "basic_string" too (re-test: bind_ips read
    # as one string, "<str? There is no member … _M_string_length.>")
    if n.startswith("std::vector<std::__cxx11::basic_string") or n.startswith("std::vector<std::string") or n.startswith("std::vector<std::basic_string"):
        return ", ".join(checked_str(sstr(x, 200)) for x in vec(v)[:20])
    if n.startswith(("std::__cxx11::basic_string", "std::basic_string")) or n == "std::string": return checked_str(sstr(v, 300))
    if n.startswith("mongo::AtomicWord") or n.startswith("std::atomic"): return simple(atom(v))
    if n in ("mongo::BSONObj", "mongo::BSONArray"): return js(bsonobj(v), 3000)
    if n.startswith("boost::optional"):
        o = opt(v); return None if o is None else simple(o)
    if n == "mongo::Date_t": return date(v)
    return None


FCV_ENUMS = ("mongo::multiversion::FeatureCompatibilityVersion", "mongo::ServerGlobalParams::FeatureCompatibility::Version")


def fcv_text(name):
    """pure: an FCV enumerator's name in the words of getParameter featureCompatibilityVersion:
    kVersion_8_0 -> 8.0, kUpgradingFrom_7_0_To_8_0 -> "upgrading from 7.0 to 8.0" """
    m = re.match(r"^k?Version_(\d+)_(\d+)$", name or "")
    if m: return "%s.%s" % m.groups()
    m = re.match(r"^k?(Upgrading|Downgrading)From_(\d+)_(\d+)_To_(\d+)_(\d+)$", name or "")
    if m: return "%s from %s.%s to %s.%s" % ((m.group(1).lower(),) + m.groups()[1:])
    return name


def enum_name(types, raw):
    """the enumerator of the first enum type in TYPES whose value is RAW, else None"""
    for tn in types:
        try: t = gdb.lookup_type(tn).strip_typedefs()
        except Exception: continue
        for f in t.fields():
            if getattr(f, "enumval", None) == raw: return f.name.split("::")[-1]
    return None


def fcv_items(sg):
    """the FCV: serverGlobalParams.featureCompatibility (8.0: a reference to the mutable FCV, whose
    first and only member is the atomic enum _version). Re-test: leaf_fields found nothing in it."""
    f = None
    for n in ("featureCompatibility", "mutableFCV"):
        try: f = sg[n]; break
        except Exception: pass
    if f is None:
        return [("version", "", "absent", "serverGlobalParams has no featureCompatibility in this build")]
    if f.type.strip_typedefs().code in (gdb.TYPE_CODE_REF, getattr(gdb, "TYPE_CODE_RVALUE_REF", -1)):
        f = f.referenced_value()
    ver, et = f, None
    for _ in range(3):
        if "_version" in fields(ver):
            ver = ver["_version"]
            try: et = ver.type.strip_typedefs().template_argument(0)
            except Exception: et = None
            break
    raw = mi32(int(f.address)) if ver is f else int(atom(ver))
    name = None
    if et is not None and et.strip_typedefs().code == gdb.TYPE_CODE_ENUM:
        name = enum_name([str(et)], raw)
    name = name or enum_name(FCV_ENUMS, raw)
    if name:
        return [("version", fcv_text(name), "read", "%s (%d)" % (name, raw))]
    return [("version", str(raw), "inferred", "the enum's raw value: its type is not in this build's debug information")]


def body(env):
    for gname in ("mongo::serverGlobalParams", "mongo::storageGlobalParams", "mongo::wiredTigerGlobalOptions"):
        def one(gname=gname):
            v = ev(gname); kv = []
            for n in fields(v):
                if n in ("parsedOpts", "argvArray"): continue
                try:
                    s = simple(v[n])
                    if s is not None and s != "":
                        kv.append((n, mg_hide(s, gname.replace("mongo::", "") + "." + n) if SECRET.search(n) and s not in ("", "0", "false") else mg_url(s)))
                except Exception as e:
                    kv.append((n, "", "absent", str(e)[:80]))
            env.section_kv(gname.replace("mongo::", ""), kv)
        section(env, gname, one)
    def parsed():
        sg = ev("mongo::serverGlobalParams")
        for title, member in (("Parsed options (getCmdLineOpts.parsed)", "parsedOpts"), ("Command line", "argvArray")):
            try:
                d, why = bsonobj(sg[member]), ""
            except Exception as e:
                d, why = None, "serverGlobalParams.%s not read: %s" % (member, dbc_errtext(e)[:160])
            if d:
                env.text(title, json.dumps(d, indent=1, default=str) if member == "parsedOpts" else js(d, 2000))
                continue
            # re-test: both sections were empty with no reason
            why = why or ("serverGlobalParams.%s is %s in this core" % (member, "an empty object" if d == {} else "not set (no buffer)"))
            items = [("options", "", "absent", why)]
            if member == "argvArray":
                try:
                    args = (core_info().get("prpsinfo") or {}).get("psargs")
                    if args: items = [("command line", args, "read", "the core's NT_PRPSINFO (the first 80 characters); " + why)]
                except Exception: pass
            env.section_kv(title, items)
    section(env, "parsedOpts", parsed)
    def fcv():
        env.section_kv("Feature compatibility version", fcv_items(ev("mongo::serverGlobalParams")))
    section(env, "featureCompatibility", fcv)
    try:
        exe = gdb.objfiles()[0].filename
        vs = rodata_versions(exe)
        if vs:
            env.fact("version", vs[0])
            env.field("version", "inferred", "X.Y.Z-N literal in the binary's .rodata%s" % ((" (also: %s)" % ", ".join(vs[1:4])) if len(vs) > 1 else ""))
    except Exception as e:
        env.note("version not read: %s" % str(e)[:100])
    now_time(env)
    env.note("The core holds the keyFile content and SCRAM credentials: treat it as a secret. Values are masked by key name here.")


if __name__ == "__main__":
    mg_run(RID, body)
