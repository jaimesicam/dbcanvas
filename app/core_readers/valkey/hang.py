# valkey.hang — the wait view of a Valkey core, rooted at what the main thread runs: its stack, the
# executing command and script with "running for", what every other thread does, and who is queued:
# clients with unread input behind the busy event loop, clients blocked on keys or on replica ACKs,
# clients whose replies are not drained. Contributes nodes and edges to the wait graph.
# Run: DBC_TYPE_DONOR=<unstripped valkey-server> gdb -q -batch -nx -x hang.py /usr/bin/valkey-server CORE
# Verified on Percona Valkey 9.1.5 (el9 aarch64), an endless EVAL 9 s in with 32 clients (lab 09-hang.py).
# Blocked clients wait on keys or replicas, not on the script: they are drawn under their own roots.
# @@LIB@@
# >>> valkey/_common.py
# Valkey reader helpers, shared by every valkey/*.py reader. The readers carry a copy of this block
# between the `# >>> valkey/_common.py` and `# <<< valkey/_common.py` lines so each script stays
# stand-alone; app/core_readers/tests/test_d_common_sync.py checks the copies (--fix rewrites them).
# Ported from coredump-lab-2026-12-19/valkey/scripts/_prelude-shared.py (run on 9.1.5, el9 aarch64).
#
# TYPES. A Percona Valkey debuginfo package carries no DWARF for Valkey's own src/ (built with DEBUG=""),
# so struct layouts are borrowed from a "type donor": an unstripped valkey-server built from the same
# source package with the same flags (app/core_readers/_tools/valkey-type-donor.sh). Every global's
# ADDRESS is taken from the packaged binary first; the donor is then loaded far away
# (add-symbol-file DONOR -o 0x100000000000) and only its TYPES are used.
#     DBC_TYPE_DONOR=/path/valkey-server gdb -q -batch -x READER.py /usr/bin/valkey-server CORE
# (VALKEY_TYPES is accepted too.) With a build that has its own types, no donor is needed.
import os, re, struct, time
try:
    import gdb
except ImportError:
    gdb = None

DONOR_OFFSET = 0x100000000000
GLOBALS = ["server", "static_configs", "curr_run_ctx", "lctx", "shared", "bio_jobs", "bio_jobs_counter", "bio_threads",
           "sentinel", "Users", "ACLLog", "DefaultUser", "used_memory_thread_padded", "used_memory", "zmalloc_used",
           "io_threads", "modules", "curr_functions_lib_ctx", "engine_manager"]
ADDR = {}
TYPES_FROM = None
SRV = None
_MEM = None            # tests replace this with a fake memory: f(addr, n) -> bytes or None


def vk_setup():
    for c in ("set pagination off", "set print pretty off", "set print object off", "set print elements 0", "set confirm off"):
        try: gdb.execute(c, to_string=True)
        except Exception: pass


def in_donor(a):
    """an address in the type donor's range (add-symbol-file -o DONOR_OFFSET): never the core's"""
    return a is not None and DONOR_OFFSET <= a < DONOR_OFFSET * 2


def pick_addr(cands, readable):
    """pure: the first candidate address outside the donor that reads, else the first outside the
    donor, else None. cands in name order (NAME, NAME.lto_priv.0 …); readable(a) -> bool"""
    ok = [a for a in cands if a and not in_donor(a)]
    for a in ok:
        if readable(a): return a
    return ok[0] if ok else None


def resolve_globals():
    """addresses from the packaged binary (LTO renames file statics: NAME.lto_priv.N). In an open
    session the donor may already be loaded: its unrenamed NAME then resolves to the donor's copy,
    which is not in the core (used_memory 0, curr_run_ctx "NULL"); such addresses are skipped."""
    for n in GLOBALS:
        if n in ADDR: continue
        cands = []
        for s in (n, n + ".lto_priv.0", n + ".lto_priv.1", n + ".lto_priv.2"):
            try:
                cands.append(int(gdb.parse_and_eval("(unsigned long)&'%s'" % s)))
            except Exception:
                pass
        a = pick_addr(cands, lambda x: mem(x, 1) is not None)
        if a is not None:
            ADDR[n] = a


_TYPES = {}            # name -> gdb.Type, for this gdb (a batch gdb sources several readers)


def type_tag(name):
    """pure: ("struct", "hashtable") for "struct hashtable", ("", "bucket") for a typedef"""
    for k in ("struct ", "union ", "enum "):
        if name.startswith(k): return k.strip(), name[len(k):].strip()
    return "", name.strip()


def _complete(t):
    try:
        return t is not None and (t.sizeof > 0 or len(t.strip_typedefs().fields()) > 0)
    except Exception:
        return t is not None


def _type_by_symbol(name):
    """the type through the symbol tables, objfile by objfile (the donor's statics included):
    gdb.lookup_type looks in the global scope of the selected frame's program, which is the
    packaged binary, and a struct defined in one file of the donor (struct hashtable, in
    hashtable.c) is a static symbol there"""
    tag, bare = type_tag(name)
    dom = gdb.SYMBOL_STRUCT_DOMAIN if tag else gdb.SYMBOL_VAR_DOMAIN
    cands = []
    try: cands.extend(gdb.lookup_static_symbols(bare, dom))
    except Exception: pass
    for o in gdb.objfiles():
        for f in ("lookup_global_symbol", "lookup_static_symbol"):
            try:
                x = getattr(o, f)(bare, dom)
                if x is not None: cands.append(x)
            except Exception: pass
    try:
        x = gdb.lookup_symbol(bare, None, dom)[0]
        if x is not None: cands.append(x)
    except Exception: pass
    for x in cands:
        try:
            if x.addr_class == gdb.SYMBOL_LOC_TYPEDEF and _complete(x.type): return x.type
        except Exception: pass
    return None


def _type_fallback(name):
    t = _type_by_symbol(name)
    if t is not None: return t
    try:
        t = gdb.parse_and_eval("(%s *)0" % name).type.target()
        if _complete(t): return t
    except Exception: pass
    # expand the compilation units that define it (by the type's name, then by a file named after
    # it: hashtable.c holds struct hashtable), then look again
    tag, bare = type_tag(name)
    for cmd in ("info types ^%s$" % re.escape(bare), "maint expand-symtabs /%s\\." % re.escape(bare)):
        try: gdb.execute(cmd, to_string=True)
        except Exception: continue
        try: return gdb.lookup_type(name)
        except Exception: pass
        t = _type_by_symbol(name)
        if t is not None: return t
    return None


def T(*names):
    for n in names:
        if n in _TYPES: return _TYPES[n]
    err = None
    for n in names:
        try:
            _TYPES[n] = gdb.lookup_type(n); return _TYPES[n]
        except Exception as e: err = e
    for n in names:
        t = _type_fallback(n)
        if t is not None:
            _TYPES[n] = t; return t
    raise gdb.error("type %s not found (%s)" % ("/".join(names), err))


def server_type():
    return T("struct valkeyServer", "struct redisServer")


def donor_loaded(d, loaded):
    """pure: the donor D is among the loaded objfile names"""
    try: rd = os.path.realpath(d)
    except Exception: rd = d
    return any(f and (f == d or os.path.realpath(f) == rd) for f in loaded)


def load_types():
    """-> None when types are available, else the reason. A configured donor is always loaded
    (once per gdb): the packaged build's debug information may name struct valkeyServer and still
    lack what only one source file defines (struct hashtable), which the donor has. Addresses
    never come from it (resolve_globals)."""
    global TYPES_FROM
    d = os.environ.get("DBC_TYPE_DONOR") or os.environ.get("VALKEY_TYPES") or ""
    own = None
    try:
        server_type(); own = "the binary's own debug information"
    except Exception:
        pass
    if not d:
        if own:
            TYPES_FROM = own; return None
        return ("no types: this build's debug information has no struct valkeyServer. Build a type donor "
                "(_tools/valkey-type-donor.sh) and set DBC_TYPE_DONOR to its unstripped valkey-server")
    if not os.path.exists(d):
        if own:
            TYPES_FROM = own; return None
        return "DBC_TYPE_DONOR=%s does not exist" % d
    try:
        if not donor_loaded(d, [o.filename for o in gdb.objfiles()]):
            gdb.execute("add-symbol-file %s -o 0x%x" % (d, DONOR_OFFSET), to_string=True)
            _TYPES.clear()
        server_type()
    except Exception as e:
        if own:
            TYPES_FROM = own; return None
        return "type donor %s could not be used: %s" % (d, e)
    TYPES_FROM = "type donor " + d
    return None


def G(name, *typ):
    """global NAME of the packaged binary, viewed as type TYP"""
    return gdb.Value(ADDR[name]).cast(T(*typ).pointer()).dereference()


def I(v):
    try: return int(v)
    except Exception: return None


def mem(addr, n):
    if _MEM is not None: return _MEM(addr, n)
    try: return bytes(gdb.selected_inferior().read_memory(addr, n))
    except Exception: return None


def u(addr, n):
    b = mem(addr, n)
    return int.from_bytes(b, "little") if b is not None else None


def cs(v, maxlen=256):
    """C string at a pointer (gdb.Value or int)"""
    a = I(v)
    if not a: return ""
    b = mem(a, maxlen)
    if b is None:
        b = b""
        for i in range(maxlen):
            c = mem(a + i, 1)
            if not c or c == b"\0": break
            b += c
    return b.split(b"\0", 1)[0].decode("utf-8", "replace")


def sdslen(a):
    """length of the sds string whose char pointer is A (the header sits before it)"""
    a = I(a)
    if not a: return None
    f = u(a - 1, 1)
    if f is None: return None
    t = f & 7
    if t == 0: return f >> 3
    if t == 1: return u(a - 3, 1)
    if t == 2: return u(a - 5, 2)
    if t == 3: return u(a - 9, 4)
    if t == 4: return u(a - 17, 8)
    return None


def sds(a, maxlen=200):
    a = I(a); n = sdslen(a)
    if n is None: return ""
    b = mem(a, min(n, maxlen)) or b""
    s = b.decode("utf-8", "replace")
    return s + ("...(%d bytes)" % n if n > maxlen else "")


def esc(s): return "".join(c if 32 <= ord(c) < 127 else "\\x%02x" % (ord(c) & 0xff) for c in s)


def field_names(t, depth=0):
    """names of a struct's fields, with those of its anonymous struct/union members (9.x client:
    `union { uint64_t raw_flag; struct ClientFlags flag; };`), which v[name] reaches directly"""
    out = []
    for x in t.strip_typedefs().fields():
        if x.name:
            out.append(x.name)
        elif depth < 4:
            try: out.extend(field_names(x.type, depth + 1))
            except Exception: pass
    return out


def has(v, f):
    try: return f in field_names(v.type)
    except Exception: return False


def sf(v, *names):
    """first field of V that exists (renames: primary_* / master_*, replicas / slaves)"""
    for n in names:
        if has(v, n): return v[n]
    raise gdb.error("none of %s in %s" % (names, v.type))


def sub(c, name):
    """a client part that 9.x allocates lazily (bstate, mstate, pubsub_data, repl_data): the struct or None.
    Before 9.0 the fields sit in the client itself: the client is returned."""
    if not has(c, name):
        return c
    v = c[name]
    if v.type.strip_typedefs().code == gdb.TYPE_CODE_PTR:
        return v.dereference() if I(v) else None
    return v


# flags: 9.x a bitfield struct `flag`; before, uint64 `flags` with CLIENT_* masks (from the source, not run)
OLD_FLAG_BITS = {"replica": 0, "primary": 1, "monitor": 2, "multi": 3, "blocked": 4, "dirty_cas": 5, "close_after_reply": 6,
                 "unblocked": 7, "close_asap": 10, "unix_socket": 11, "readonly": 17, "pubsub": 18, "tracking": 31,
                 "tracking_broken_redir": 32, "tracking_bcast": 33}
FLAG_ALIASES = {"replica": ("replica", "slave"), "primary": ("primary", "master")}


def cflag(c, name):
    if has(c, "flag"):
        f = c["flag"]
        for n in FLAG_ALIASES.get(name, (name,)):
            if has(f, n): return bool(I(f[n]))
        return False
    if has(c, "flags") and name in OLD_FLAG_BITS:
        return bool((I(c["flags"]) or 0) >> OLD_FLAG_BITS[name] & 1)
    return False


FLAG_CHARS = (("primary", "M"), ("pubsub", "P"), ("multi", "x"), ("blocked", "b"), ("tracking", "t"),
              ("tracking_broken_redir", "R"), ("tracking_bcast", "B"), ("dirty_cas", "d"), ("close_after_reply", "c"),
              ("unblocked", "u"), ("close_asap", "A"), ("unix_socket", "U"), ("readonly", "r"), ("no_evict", "e"),
              ("no_touch", "T"), ("import_source", "I"))


def flags_text(f):
    """dict of flag name -> bool -> CLIENT LIST flags string (pure)"""
    s = ""
    if f.get("replica"): s += "O" if f.get("monitor") else "S"
    for name, ch in FLAG_CHARS:
        if f.get(name): s += ch
    return s or "N"


def client_flags(c):
    names = ["replica", "monitor"] + [n for n, ch in FLAG_CHARS]
    return dict((n, cflag(c, n)) for n in names)


# -- robj: 8.1+ embeds key, expire and small values after an 8-byte header; before, `ptr` holds the value
def robj_val_addr(o):
    a = I(o.address)
    if not has(o, "hasembval"):
        return I(o["ptr"])
    if I(o["hasembval"]):
        d = a + 8
        if I(o["hasexpire"]): d += 8
        if I(o["hasembkey"]):
            hs = u(d, 1); d += 1 + hs; d += sdslen(d) + 1
        return d + 3              # sdsHdrSize(SDS_TYPE_8)
    return u(a + 8, 8)


def robj_key(o):
    if not has(o, "hasembkey") or not I(o["hasembkey"]): return None
    a = I(o.address)
    d = a + 8 + (0 if I(o["hasembval"]) else 8)
    if I(o["hasexpire"]): d += 8
    hs = u(d, 1)
    return sds(d + 1 + hs, 120)


def robj_expire(o):
    if not has(o, "hasexpire") or not I(o["hasexpire"]): return None
    a = I(o.address); return u(a + 8 + (0 if I(o["hasembval"]) else 8), 8)


def robj_type():
    return T("struct serverObject", "struct redisObject").pointer()


def robj_str(o, maxlen=200):
    """string value of a robj (OBJ_STRING); int encoding prints the number"""
    if o is None or not I(o): return ""
    if o.type.code == gdb.TYPE_CODE_PTR:
        o = o.cast(robj_type()).dereference()
    if I(o["type"]) != 0: return "<type %d>" % I(o["type"])
    if I(o["encoding"]) == 1:
        v = robj_val_addr(o) if not has(o, "hasembval") else u(I(o.address) + 8, 8)
        v = v or 0
        return str(v - (1 << 64) if v >> 63 else v)
    return sds(robj_val_addr(o), maxlen)


# -- containers
def list_iter(lp, limit=100000):
    """adlist: yields listNode.value (void*)"""
    if not I(lp): return
    n = lp.dereference()["head"]; i = 0
    while I(n) and i < limit:
        yield n.dereference()["value"]; n = n.dereference()["next"]; i += 1


def list_len(lp):
    return I(lp.dereference()["len"]) if I(lp) else 0


def ht_iter(htp, limit=1000000):
    """hashtable (8.1+ src/hashtable.c): yields entry pointers. 64-byte buckets: presence bits, 7 hash
    bytes, 7 entry pointers; when 'chained' the last slot points to a child bucket."""
    if not I(htp): return
    ht = htp.cast(T("struct hashtable").pointer()).dereference()
    bt = T("bucket").pointer(); cnt = 0
    for t in (0, 1):
        exp = I(ht["bucket_exp"][t]); tab = ht["tables"][t]
        if exp is None or exp < 0 or not I(tab): continue
        for i in range(1 << exp):
            b = (tab + i)
            while I(b):
                bb = b.dereference(); pres = I(bb["presence"]); ch = I(bb["chained"])
                for p in range(7 - (1 if ch else 0)):
                    if pres & (1 << p):
                        yield bb["entries"][p]; cnt += 1
                        if cnt >= limit: return
                b = bb["entries"][6].cast(bt) if ch else None


def ht_size(htp):
    if not I(htp): return 0
    ht = htp.cast(T("struct hashtable").pointer()).dereference()
    return I(ht["used"][0]) + I(ht["used"][1])


def dict_iter(dp, limit=100000):
    """dict (src/dict.c): yields (key void*, val void*)"""
    if not I(dp): return
    d = dp.cast(T("struct dict").pointer()).dereference(); det = T("struct dictEntry").pointer(); cnt = 0
    for t in (0, 1):
        exp = I(d["ht_size_exp"][t]); tab = d["ht_table"][t]
        if exp is None or exp < 0 or not I(tab): continue
        for i in range(1 << exp):
            e = tab[i]
            while I(e):
                if I(e) & 1:      # no_value entry: the pointer is the key, tagged
                    yield gdb.Value(I(e) & ~7).cast(T("void").pointer()), None; cnt += 1
                    break
                ee = e.cast(det).dereference()
                yield ee["key"], ee["v"]["val"]; cnt += 1
                if cnt >= limit: return
                e = ee["next"]


def dict_size(dp):
    if not I(dp): return 0
    d = dp.cast(T("struct dict").pointer()).dereference()
    return I(d["ht_used"][0]) + I(d["ht_used"][1])


def any_iter(p, limit=100000):
    """values of a hashtable (8.1+) or a dict (before): yields pointers"""
    tn = str(p.type.strip_typedefs().target()) if p.type.strip_typedefs().code == gdb.TYPE_CODE_PTR else ""
    if "hashtable" in tn:
        for e in ht_iter(p, limit): yield e
    else:
        for k, v in dict_iter(p, limit): yield v if v is not None else k


def any_size(p):
    tn = str(p.type.strip_typedefs().target()) if p.type.strip_typedefs().code == gdb.TYPE_CODE_PTR else ""
    return ht_size(p) if "hashtable" in tn else dict_size(p)


def rax_iter(head, limit=10000):
    """rax (src/rax.c) from the head node address: yields (key bytes, value pointer int or None).
    Node: 4-byte header iskey:1 isnull:1 iscompr:1 size:29, the edge bytes, padding to 8, child
    pointers, then the value pointer. Pure over mem()."""
    if not head: return
    stack = [(head, b"")]; n = 0
    while stack and n < limit:
        a, key = stack.pop(); h = u(a, 4)
        if h is None: continue
        iskey, isnull, iscompr, size = h & 1, (h >> 1) & 1, (h >> 2) & 1, h >> 3
        pad = (8 - ((size + 4) % 8)) & 7; base = a + 4 + size + pad
        nchild = 1 if iscompr else size
        if iskey:
            yield key, (u(base + 8 * nchild, 8) if not isnull else None); n += 1
        data = mem(a + 4, size) or b""
        if iscompr:
            if size: stack.append((u(base, 8), key + data))
        else:
            for i in range(size - 1, -1, -1): stack.append((u(base + 8 * i, 8), key + data[i:i + 1]))


def rax_of(rp):
    if not I(rp): return 0
    return I(rp.cast(T("rax").pointer()).dereference()["head"])


def slot_ranges(bitmap):
    """cluster slot bitmap (2048 bytes) -> '0-5460 6000' (pure)"""
    out = []; s = None
    for i in range(16385):
        on = i < 16384 and (bitmap[i >> 3] >> (i & 7)) & 1
        if on and s is None: s = i
        if not on and s is not None:
            out.append("%d-%d" % (s, i - 1) if i - 1 > s else str(s)); s = None
    return " ".join(out)


# -- secrets
def vk_hide(value, label):
    """one secret, masked: "******** (set, N bytes[, ref sN])" through _lib/mask.py's masked() when
    _lib is inlined (in a run by the app the ref is what Reveal answers), else "********" (loaded bare)"""
    mk = globals().get("masked")
    if mk is None:
        return "********"
    if value is None or value == "":
        return value
    if globals().get("dbc_raw") and dbc_raw():
        return value
    return mk(value, label)


def vk_mask_argv(args):
    """never show credentials (pure): AUTH <all>, HELLO ... AUTH user pass, MIGRATE ... AUTH pass |
    AUTH2 user pass, ACL SETUSER >pass <pass #hash !hash, CONFIG SET *pass*|*auth* values"""
    if not args: return args
    c = args[0].lower(); out = list(args)
    if c == "auth": return [args[0]] + [vk_hide(a, "AUTH argument") for a in args[1:]]
    for i, a in enumerate(args):
        if i == 0: continue
        al = a.lower()
        if c == "migrate":
            if al == "auth" and i + 1 < len(out): out[i + 1] = vk_hide(args[i + 1], "MIGRATE AUTH password")
            if al == "auth2" and i + 2 < len(out): out[i + 2] = vk_hide(args[i + 2], "MIGRATE AUTH2 password")
        elif al in ("auth", "auth2"):
            for j, what in ((i + 1, "user"), (i + 2, "password")):
                if j < len(out): out[j] = vk_hide(args[j], "%s %s %s" % (args[0].upper(), a.upper(), what))
    if c == "acl":
        out = [a if i < 3 or a[:1] not in "><#!" else a[:1] + vk_hide(a[1:], "ACL %s %s" % (
            "SETUSER" if len(args) < 2 else args[1].upper(), "password" if a[:1] in "><" else "password hash"))
               for i, a in enumerate(out)]
    if c == "config" and len(args) > 2 and args[1].lower() == "set":
        for i in range(2, len(out) - 1, 2):
            if re.search(r"pass|auth", out[i].lower()): out[i + 1] = vk_hide(args[i + 1], "CONFIG SET " + args[i])
    return out


def mask_raw(s, label="query buffer"):
    """a raw buffer (RESP) that may hold AUTH/HELLO/a password: hidden whole; with _lib inlined the
    hidden buffer is masked too (length, and a Reveal ref in a run by the app)"""
    if not re.search(r"auth|hello|pass", s, re.I):
        return s
    hid = "[hidden: buffer contains AUTH/HELLO/pass]"
    if globals().get("masked") is None:
        return hid
    if globals().get("dbc_raw") and dbc_raw():
        return s
    return hid + " " + vk_hide(s, label)


def mask_val(s, label=None):
    """a sensitive config's value: (empty), or ******** (set, N bytes[, ref sN])"""
    if not s: return "(empty)"
    if globals().get("masked") is None:
        return "******** (set, %d bytes)" % len(s.encode("utf-8") if isinstance(s, str) else s)
    return vk_hide(s, label or "sensitive config")


# -- version: VALKEY_VERSION is a literal in .rodata, beside REDIS_VERSION ("7.2.4", kept for compatibility)
def elf_section(path, name):
    with open(path, "rb") as f:
        eh = f.read(64)
        if eh[:4] != b"\x7fELF" or eh[4] != 2: return None
        shoff, = struct.unpack_from("<Q", eh, 0x28); shentsize, shnum, shstrndx = struct.unpack_from("<HHH", eh, 0x3A)
        f.seek(shoff); sh = f.read(shentsize * shnum)
        ent = [struct.unpack_from("<IIQQQQIIQQ", sh, i * shentsize) for i in range(shnum)]
        f.seek(ent[shstrndx][4]); strtab = f.read(ent[shstrndx][5])
        for e in ent:
            if strtab[e[0]:strtab.index(b"\0", e[0])].decode("ascii", "replace") == name:
                if e[1] == 8: return None       # SHT_NOBITS (a .debug file)
                f.seek(e[4]); return f.read(e[5])
    return None


def version_candidates(rodata):
    """standalone 'X.Y.Z' strings in .rodata, highest first (pure)"""
    c = set(m.group(1).decode() for m in re.finditer(rb"\x00(\d{1,2}\.\d{1,2}\.\d{1,3})\x00", rodata or b""))
    return sorted(c, key=lambda v: [int(x) for x in v.split(".")], reverse=True)


def binary_version(path):
    try:
        c = version_candidates(elf_section(path, ".rodata"))
        c = [v for v in c if int(v.split(".")[0]) >= 7]
        return c[0] if c else None
    except Exception:
        return None


def vk_facts(env):
    env.fact("engine", "valkey")
    try:
        exe = gdb.objfiles()[0].filename
        v = binary_version(exe)
        if v:
            env.fact("version", v)
            env.field("version", "inferred", "highest X.Y.Z literal in the binary's .rodata (VALKEY_VERSION; REDIS_VERSION is 7.2.4)")
        d = os.environ.get("DBC_TYPE_DONOR") or os.environ.get("VALKEY_TYPES")
        if d and v and os.path.exists(d) and TYPES_FROM and TYPES_FROM.startswith("type donor"):
            dv = binary_version(d)
            if dv and dv != v:
                env.error("type donor is version %s but the binary is %s: its struct layouts are not sound for this core" % (dv, v))
    except Exception as e:
        env.error("version: %s" % e)


def section(env, title, fn):
    try:
        fn(); return True
    except Exception as e:
        env.error("%s: %s" % (title, str(e)[:300])); return False


def vk_run(rid, body, need_types=True):
    """frame of every valkey reader: addresses, then types (donor), then the body; one emit"""
    global SRV
    env = Env(rid)
    try:
        vk_setup()
        resolve_globals()
        if "server" not in ADDR:
            env.ok = False
            env.error("symbol 'server' not found: not a valkey-server binary, or the binary does not match the core")
        else:
            why = load_types() if need_types else None
            vk_facts(env)
            if why:
                env.ok = False; env.error(why); env.fact("needs", "types")
            else:
                if need_types or TYPES_FROM:
                    try: SRV = G("server", "struct valkeyServer", "struct redisServer")
                    except Exception: SRV = None
                if TYPES_FROM: env.note("types from " + TYPES_FROM)
                body(env)
    except Exception as e:
        env.ok = False
        env.error("%s: %s" % (type(e).__name__, str(e)[:400]))
    emit(env)
    return env


def clock(env):
    """cached clocks of the server struct: (unixtime s, mstime ms, cmd_time_snapshot ms)"""
    ut, ms = I(SRV["unixtime"]), I(SRV["mstime"])
    snap = I(SRV["cmd_time_snapshot"]) if has(SRV, "cmd_time_snapshot") else None
    return ut, ms, snap


def ts_text(sec):
    try: return time.strftime("%Y-%m-%d %H:%M:%S UTC", time.gmtime(sec))
    except Exception: return "?"


def argv_list(av, ac, maxargs=12, maxlen=80):
    out = []
    rp = robj_type()
    for i in range(min(ac or 0, maxargs)):
        out.append(robj_str(av[i].cast(rp), maxlen))
    out = [esc(a) for a in vk_mask_argv(out)]
    if (ac or 0) > maxargs: out.append("...(%d args)" % ac)
    return out


def client_name(c):
    try: return robj_str(c["name"]) if I(c["name"]) else ""
    except Exception: return ""


BLOCK_TYPES = {0: "none", 1: "list", 2: "wait", 3: "module", 4: "stream", 5: "zset", 6: "postpone", 7: "shutdown"}


def btype_name(v):
    """blocking type by its enumerator name from the types (BLOCKED_LIST -> list), else the 9.x table"""
    for tn in ("enum blocking_type", "blocking_type"):
        try:
            for f in gdb.lookup_type(tn).strip_typedefs().fields():
                if f.enumval == v: return f.name.replace("BLOCKED_", "").lower()
        except Exception:
            pass
    return BLOCK_TYPES.get(v, str(v))


def gf(fn, d=None):
    try: return fn()
    except Exception: return d
# <<< valkey/_common.py

RID = "valkey.hang"


def thread_kind(frames):
    s = " ".join(frames)
    if "bioProcessBackgroundJobs" in s:
        return "bio worker" + (" (idle on its condvar)" if "pthread_cond_wait" in s or "cond_wait" in s else " (running a job)")
    if "background_thread" in s: return "jemalloc background thread"
    if "IOThread" in s or "ioThread" in s: return "io thread"
    return "?"


def busy_answered(last_interaction, snap_ms):
    """a client whose last interaction (unix s) is after the running command started (unix ms) (pure)"""
    return bool(last_interaction and snap_ms) and last_interaction > snap_ms // 1000


def hang_graph(main, exe, clients, replicas):
    """pure: main {"lwp", "frames"}, exe None | {"id","name","argv","for_s","script","timedout"},
    clients [{"id","name","addr","blocked": None | {"type","keys","numreplicas","reploffset","timeout_s"},
    "unprocessed","unsent","multi"}], replicas int -> (nodes [(id, kind, label, extra)], edges [(from, to, kind, object, since)], root)"""
    nodes, edges = [], []
    if exe:
        root = "client:%d" % exe["id"]
        what = "runs %s" % exe["argv"]
        if exe.get("script"): what += "; script %s%s" % (exe["script"], " TIMED OUT: other clients get -BUSY" if exe.get("timedout") else "")
        # kind "session": a client node is "outside the process" to the graph (a wait on it ends a
        # chain); the executing client is the server's own work on the main thread
        nodes.append((root, "session", "client %d %s" % (exe["id"], exe.get("name") or ""), {"lwp": main["lwp"], "doing": exe["argv"], "state": "running",
                      "sub": "executing on the main thread for >= %.1f s" % exe["for_s"] if exe.get("for_s") is not None else "executing on the main thread"}))
        root_text = "client id %d (%s) %s" % (exe["id"], exe.get("name") or "", what)
        if exe.get("for_s") is not None: root_text += " for >= %.1f s" % exe["for_s"]
    else:
        root = "thread:%d" % main["lwp"]
        idle = any("aeApiPoll" in f or "epoll" in f for f in main["frames"][:4])
        nodes.append((root, "thread", "main thread", {"lwp": main["lwp"], "doing": main["frames"][0] if main["frames"] else "?",
                      "sub": "event loop idle" if idle else "running", "state": None if idle else "running"}))
        root_text = "main thread %s" % ("idle in the event loop (epoll)" if idle else "in " + (main["frames"][0] if main["frames"] else "?"))
    loop = "the single-threaded event loop, busy: %s" % root_text
    # A command that holds the main thread (a busy script, a long command) is the root: nothing
    # else is served until it returns, so every queued client, and whatever blocked clients wait
    # for (pushes from other clients, replica ACKs), waits behind it.
    busy = bool(exe) and (exe.get("timedout") or (exe.get("for_s") or 0) >= 1.0)
    since = exe.get("for_s") if exe else None
    held = []
    for c in clients:
        cid = "client:%d" % c["id"]
        lab = "client %d %s" % (c["id"], c.get("name") or "")
        b = c.get("blocked")
        if b:
            if b["type"] == "wait":
                obj = "obj:replica acks at offset %d" % b["reploffset"]
                nodes.append((cid, "client", lab, {"sub": "WAIT"}))
                nodes.append((obj, "object", "%d replica ACKs at offset %d" % (b["numreplicas"], b["reploffset"]),
                              {"why": "%d replica(s) attached%s" % (replicas, ": never satisfied" if b["numreplicas"] > replicas else "")}))
                edges.append((cid, obj, "replication", "WAIT %d replicas at offset %d" % (b["numreplicas"], b["reploffset"]), None))
                if obj not in held: held.append(obj)
            else:
                keys = ", ".join(b.get("keys") or []) or "?"
                obj = "obj:keys %s" % keys
                nodes.append((cid, "client", lab, {"sub": "blocked (%s)" % b["type"]}))
                nodes.append((obj, "object", "keys %s" % keys, {"why": "data from another client wakes it"}))
                edges.append((cid, obj, "lock", "blocked %s on %s, %s" % (b["type"], keys, "no timeout" if b.get("timeout_s") is None else "times out in %.1f s" % b["timeout_s"]), None))
                if obj not in held: held.append(obj)
        if c.get("unprocessed") and exe:
            nodes.append((cid, "client", lab, {"sub": "%d bytes of input not processed" % c["unprocessed"]}))
            edges.append((cid, root, "client", loop, since if busy else None))
        elif busy and exe.get("timedout") and c.get("busy_answered") and not b:
            # a command that came in while the script ran past its time limit was answered -BUSY by
            # processEventsWhileBlocked: nothing is queued, but it is behind the script all the same
            cmd = (c.get("lastcmd") or "a command").upper()
            nodes.append((cid, "client", lab, {"sub": "%s answered -BUSY" % cmd}))
            edges.append((cid, root, "client", "%s answered -BUSY while the script holds the event loop; nothing queued" % cmd, None))
        if (c.get("unsent") or 0) > 1000000:
            peer = "peer:%s" % (c.get("addr") or "client %d" % c["id"])
            nodes.append((cid, "client", lab, {"sub": "slow consumer"}))
            nodes.append((peer, "peer", c.get("addr") or "client %d" % c["id"], {}))
            edges.append((cid, peer, "network", "%.1f MB of replies not read by the client" % (c["unsent"] / 1e6), None))
    if busy:
        for obj in held:
            edges.append((obj, root, "client", "served only by the main thread, which is busy: " + root_text, since))
    return nodes, edges, root_text


def body(env):
    ct = T("struct client").pointer(); ut, ms, snap = clock(env)
    pid = I(SRV["pid"]); main = None; others = []
    inf = gdb.selected_inferior()
    for th in sorted(inf.threads(), key=lambda t: t.num):
        th.switch(); f = gdb.newest_frame(); st = []
        while f is not None and len(st) < 25:
            st.append(f.name() or "??")
            try: f = f.older()
            except gdb.error: break
        if th.ptid[1] == pid: main = {"lwp": pid, "frames": st}
        else: others.append({"lwp": th.ptid[1], "frames": " <- ".join(st[:5]), "kind": thread_kind(st)})
    if main is None:
        main = {"lwp": pid, "frames": ["?"]}
        env.note("the main thread (LWP = pid %d) is not in this core: a crash core can lose threads" % pid)
    exe = None; ea = gf(lambda: I(SRV["executing_client"]), 0)
    if ea:
        c = gdb.Value(ea).cast(ct).dereference()
        exe = {"id": I(c["id"]), "name": client_name(c), "argv": " ".join(gf(lambda: argv_list(c["argv"], I(c["argc"]), 10, 100), ["?"])),
               "for_s": (ms - snap) / 1000.0 if (ms and snap) else None}
        rc = u(ADDR["curr_run_ctx"], 8) if "curr_run_ctx" in ADDR else 0
        if rc:
            r = gdb.Value(rc).cast(T("struct scriptRunCtx").pointer()).dereference(); fl = I(r["flags"])
            exe["script"] = cs(r["funcname"], 60); exe["timedout"] = bool(fl & 8)
    clients = []; nrep = list_len(sf(SRV, "replicas", "slaves"))
    for v in list_iter(SRV["clients"]):
        if I(v) == ea: continue
        c = v.cast(ct).dereference(); bs = sub(c, "bstate")
        d = {"id": I(c["id"]), "name": client_name(c), "addr": gf(lambda: sds(c["peerid"]), "") or None,
             "unsent": gf(lambda: I(c["reply_bytes"]), 0)}
        if cflag(c, "blocked") and bs is not None:
            bt = btype_name(I(bs["btype"])); to = I(bs["timeout"])
            d["blocked"] = {"type": bt, "keys": gf(lambda: [robj_str(k, 40) for k, _ in dict_iter(bs["keys"], 5)], []),
                            "numreplicas": gf(lambda: I(bs["numreplicas"]), 0), "reploffset": gf(lambda: I(bs["reploffset"]), 0),
                            "timeout_s": ((to - ms) / 1000.0) if to else None}
        # it spoke after the running command started (seconds; the command started at snap ms): a
        # command it sent then was answered -BUSY once the script ran past its limit
        li = gf(lambda: I(c["last_interaction"]))
        d["busy_answered"] = busy_answered(li, snap)
        d["lastcmd"] = gf(lambda: sds(c["lastcmd"].dereference()["fullname"]) if I(c["lastcmd"]) else "", "")
        qb = gf(lambda: sdslen(c["querybuf"]) if I(c["querybuf"]) else 0, 0) or 0
        d["unprocessed"] = max(0, qb - (gf(lambda: I(c["qb_pos"]), 0) or 0))
        if cflag(c, "multi"): d["multi"] = gf(lambda: I(sub(c, "mstate")["count"]))
        clients.append(d)
    behind_busy = lambda c: bool(exe and exe.get("timedout") and c.get("busy_answered") and not c.get("blocked") and not c.get("unprocessed"))
    nodes, edges, root_text = hang_graph(main, exe, clients, nrep)
    for nid, kind, label, extra in nodes: env.node(nid, kind, label, **extra)
    for f, t, k, o, s in edges: env.edge(f, t, k, o, s)
    env.section_kv("Main thread", [("root", root_text), ("LWP", main["lwp"]), ("stack", " <- ".join(main["frames"]))])
    env.section_table("Other threads", [("lwp", "LWP"), ("kind", "Kind"), ("frames", "Top frames")], others)
    env.section_table("Clients queued or waiting", [("id", "Id"), ("name", "Name"), ("why", "Waits for")],
                      [{"id": c["id"], "name": c["name"], "why": "; ".join(x for x in (
                          ("blocked %s on %s" % (c["blocked"]["type"], c["blocked"]["keys"] or "replica ACKs")) if c.get("blocked") else "",
                          ("%d bytes of input not processed" % c["unprocessed"]) if c.get("unprocessed") else "",
                          ("%d bytes of replies not drained" % c["unsent"]) if (c.get("unsent") or 0) > 1000000 else "",
                          ("inside MULTI, %s queued" % c["multi"]) if c.get("multi") is not None else "",
                          ("%s answered -BUSY: behind the script, nothing queued" % (c.get("lastcmd") or "a command").upper())
                          if behind_busy(c) else "") if x)}
                       for c in clients if c.get("blocked") or c.get("unprocessed") or (c.get("unsent") or 0) > 1000000 or c.get("multi") is not None
                       or behind_busy(c)])
    env.section_kv("Event loop", [("paused actions", "0x%x" % (gf(lambda: I(SRV["paused_actions"]), 0) or 0)),
                                  ("postponed / unblocked / pending write", "%s / %s / %s" % (gf(lambda: list_len(SRV["postponed_clients"])), gf(lambda: list_len(SRV["unblocked_clients"])), gf(lambda: list_len(SRV["clients_pending_write"]))))])
    env.fact("valkey_hang", {"root": root_text, "executing": exe is not None, "script_timed_out": bool(exe and exe.get("timedout"))})
    env.note("During a busy script new commands are answered -BUSY from processEventsWhileBlocked: they do not queue (see errorstat_BUSY).")


if __name__ == "__main__":
    vk_run(RID, body)
