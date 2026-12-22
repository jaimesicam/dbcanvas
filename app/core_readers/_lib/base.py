# _lib/base.py: the reader envelope (Env, emit, run_reader), flags, timing, and safe reads of
# gdb values (fld with name fallbacks, std::atomic / chrono raw reads, C strings, static
# symbols from the debug file's ELF .symtab). Inlined into every reader by the loader.
# requires: (none)
import json, os, re, struct, sys, time
try:
    import gdb  # noqa: F401  (absent when the pure helpers are unit-tested)
except ImportError:
    gdb = None

DBC_ENVELOPE_V = 1


# ------------------------------------------------------------------------------ flags
def dbc_flag(name, default=None):
    """A run flag: a global set with -ex 'py NAME=…' (gdb's __main__), else the environment."""
    m = sys.modules.get("__main__")
    if m is not None and hasattr(m, name):
        return getattr(m, name)
    g = globals()
    if name in g:
        return g[name]
    return os.environ.get(name, default)


def dbc_truthy(v):
    return v not in (None, "", 0, "0", False, "false", "no", "off")


# ------------------------------------------------------------------------------ secrets (spec 12)
# A masked value stays masked in the envelope. When the app runs a reader it sets DBC_SECRETS: a
# masked value then also carries a ref ("******** (set, N bytes, ref s3)"), and emit prints, before
# the envelope's line, one `<<DBCANVAS-SECRETS id>> {"s3": {"label": …, "value": …}}` line with the
# values of the refs that envelope names. The app takes that line out of gdb's output, keeps the
# values encrypted for Reveal and never stores the line with the envelope. A run by hand, the kit,
# the text report and DBC_RAW never print it (and show no refs).
DBC_SECRETS_TAG = "<<DBCANVAS-SECRETS %s>> "
_DBC_SECRET_REF = re.compile(r", ref (s[0-9]+)\)")


def dbc_secrets_on():
    return dbc_truthy(dbc_flag("DBC_SECRETS")) and not dbc_truthy(dbc_flag("DBC_TEXT"))


def _dbc_secret_store():
    """{n, by: {(label, value): ref}, val: {ref: (label, value)}}, kept in gdb's __main__ so readers
    sourced one after another (and the per-core cache they share) never reuse a ref"""
    m = sys.modules.get("__main__")
    st = getattr(m, "_DBC_SECRETS", None) if m is not None else None
    if st is None:
        st = globals().get("_DBC_SECRETS_LOCAL")
    if st is None:
        st = {"n": 0, "by": {}, "val": {}}
        try:
            setattr(m, "_DBC_SECRETS", st)
        except Exception:
            globals()["_DBC_SECRETS_LOCAL"] = st
    return st


def dbc_secret_ref(label, value):
    """the ref of a masked value (the same value under the same label keeps its ref), or None
    when this run keeps no secrets"""
    if not dbc_secrets_on() or value is None or value == "": return None
    if isinstance(value, (bytes, bytearray)): value = bytes(value).decode("utf-8", "replace")
    value = str(value); label = str(label or "")
    st = _dbc_secret_store()
    ref = st["by"].get((label, value))
    if ref is None:
        st["n"] += 1
        ref = "s%d" % st["n"]
        st["by"][(label, value)] = ref; st["val"][ref] = (label, value)
    return ref


def dbc_secrets_line(rid, text):
    """the secrets line for an envelope's JSON text, or '' when it names no ref"""
    if not dbc_secrets_on(): return ""
    st = _dbc_secret_store(); out = {}
    for ref in _DBC_SECRET_REF.findall(text):
        if ref in st["val"] and ref not in out:
            label, value = st["val"][ref]
            out[ref] = {"label": label, "value": value}
    if not out: return ""
    return DBC_SECRETS_TAG % rid + json.dumps(out, separators=(",", ":"), ensure_ascii=True) + "\n"


# ------------------------------------------------------------------------------ timing
class Timer(object):
    """with Timer() as t: …; t.ms"""
    def __enter__(self):
        self.t0 = time.time(); self.ms = 0; return self

    def __exit__(self, *a):
        self.ms = int((time.time() - self.t0) * 1000); return False


def iso_ms(ts):
    """epoch seconds (float) → RFC3339 UTC with milliseconds: 2026-12-19T10:33:58.290Z"""
    ts = float(ts)
    ms = int(round((ts - int(ts)) * 1000))
    sec = int(ts)
    if ms >= 1000:
        sec += 1; ms -= 1000
    return time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(sec)) + ".%03dZ" % ms


# ------------------------------------------------------------------------------ per-core cache
# Readers sourced one after another into the same gdb share __main__; this cache survives the
# re-inlining of the helpers (it is fetched from __main__, not re-created) and is keyed by core.
def dbc_cache():
    m = sys.modules.get("__main__")
    store = getattr(m, "_DBC_CACHE", None) if m is not None else None
    if store is None:
        store = {}
        if m is not None:
            setattr(m, "_DBC_CACHE", store)
    key = core_key()
    if store.get("_key") != key:
        store.clear(); store["_key"] = key
    return store


def core_key():
    p = core_path()
    try:
        st = os.stat(p); return "%s:%d:%d" % (p, st.st_size, int(st.st_mtime))
    except Exception:
        return str(p)


# ------------------------------------------------------------------------------ the envelope
_STATES = ("read", "inferred", "absent")


class Env(object):
    """Everything one reader returns. Never raises from its own methods."""

    def __init__(self, rid):
        self.rid = rid; self.t0 = time.time(); self.ok = True
        self.sections = []; self.fields = {}; self.nodes = {}; self.node_order = []
        self.edges = []; self._edge_keys = set(); self.times = []; self.facts = {}
        self.notes = []; self.errors = []

    # sections ---------------------------------------------------------------
    def section_table(self, title, columns, rows):
        cols = []
        for c in columns:
            if isinstance(c, dict): cols.append({"key": c["key"], "label": c.get("label", c["key"])})
            elif isinstance(c, (tuple, list)): cols.append({"key": c[0], "label": c[1] if len(c) > 1 else c[0]})
            else: cols.append({"key": str(c), "label": str(c)})
        self.sections.append({"title": title, "kind": "table", "columns": cols, "rows": [dict(r) for r in rows]})

    def section_kv(self, title, items):
        out = []
        for it in items:
            if isinstance(it, dict):
                d = dict(it)
            else:
                it = list(it) + [None] * 4
                d = {"label": it[0], "value": it[1], "state": it[2] or ("absent" if it[1] is None else "read")}
                if it[3]: d["why"] = it[3]
            if d.get("state") not in _STATES: d["state"] = "absent" if d.get("value") is None else "read"
            if d.get("value") is None: d["value"] = ""
            out.append(d)
        self.sections.append({"title": title, "kind": "kv", "items": out})

    def text(self, title, text):
        self.sections.append({"title": title, "kind": "text", "text": text})

    # fields, facts, notes ---------------------------------------------------
    def field(self, name, state, why=None):
        if state not in _STATES: state = "inferred"
        d = {"state": state}
        if why: d["why"] = str(why)
        self.fields[name] = d

    def fact(self, key, value):
        self.facts[key] = value

    def note(self, s):
        self.notes.append(str(s))

    def error(self, s):
        self.errors.append(str(s)[:500])

    def time(self, bound, ts, source, inferred=False):
        """inferred: worked out (a monotonic clock aligned to UTC), not read as a wall-clock time;
        the verdict sets such a bound aside when a read one contradicts it"""
        if bound not in ("lower", "upper", "point"): raise ValueError(bound)
        if isinstance(ts, (int, float)): ts = iso_ms(ts)
        t = {"bound": bound, "ts": ts, "source": source}
        if inferred: t["inferred"] = True
        self.times.append(t)

    # graph ------------------------------------------------------------------
    def node(self, id, kind, label=None, sub=None, lwp=None, doing=None, **extra):
        n = self.nodes.get(id)
        if n is None:
            n = {"id": id, "kind": kind, "label": label if label is not None else id}
            self.nodes[id] = n; self.node_order.append(id)
        elif label: n["label"] = label
        if sub is not None: n["sub"] = sub
        if lwp is not None: n["lwp"] = int(lwp)
        if doing is not None: n["doing"] = doing
        for k, v in extra.items():
            if v is not None: n[k] = v
        return id

    def edge(self, frm, to, kind, object=None, since_s=None, evidence=None, **extra):
        key = (frm, to, kind)
        if key in self._edge_keys: return
        self._edge_keys.add(key)
        e = {"from": frm, "to": to, "kind": kind, "object": object or "", "since_s": since_s,
             "evidence": evidence or self.rid}
        for k, v in extra.items():
            if v is not None: e[k] = v
        self.edges.append(e)

    def holds(self, holder, obj, object=None):
        self.edge(holder, obj, "holds", object)

    # guarded steps ----------------------------------------------------------
    def guard(self, what, field=None):
        """with env.guard("fil_system"): … records 'what: error' and goes on."""
        return _Guard(self, what, field)

    def to_dict(self):
        d = {"reader": self.rid, "v": DBC_ENVELOPE_V, "ok": bool(self.ok),
             "took_ms": int((time.time() - self.t0) * 1000), "sections": self.sections}
        if self.fields: d["fields"] = self.fields
        if self.nodes or self.edges:
            d["graph"] = {"nodes": [self.nodes[i] for i in self.node_order], "edges": self.edges}
        if self.times: d["time"] = self.times
        if self.facts: d["facts"] = self.facts
        if self.notes: d["notes"] = self.notes
        if self.errors: d["errors"] = self.errors
        return d


class _Guard(object):
    def __init__(self, env, what, field):
        self.env = env; self.what = what; self.fld = field; self.failed = False

    def __enter__(self): return self

    def __exit__(self, et, ev_, tb):
        if et is None: return False
        if et in (KeyboardInterrupt, SystemExit): return False
        self.failed = True
        self.env.error("%s: %s" % (self.what, dbc_errtext(ev_)))
        if self.fld: self.env.field(self.fld, "absent", dbc_errtext(ev_))
        return True


def dbc_errtext(ex):
    s = str(ex).strip().splitlines()
    s = s[0] if s else ex.__class__.__name__
    return s[:300]


def emit(env, out=None):
    """Print the reader's result: one '<<DBCANVAS id>> json' line, or a text report when DBC_TEXT."""
    out = out or sys.stdout
    d = env.to_dict()
    if dbc_truthy(dbc_flag("DBC_TEXT")):
        out.write(render_text(d)); out.flush(); return
    text = json.dumps(d, separators=(",", ":"), default=str, ensure_ascii=True)
    sec = dbc_secrets_line(env.rid, text)  # before the envelope: the app strips it (spec 12)
    if sec: out.write(sec)
    out.write("<<DBCANVAS %s>> %s\n" % (env.rid, text))
    out.flush()


def run_reader(rid, main):
    """env = Env(rid); main(env); emit(env), whatever happens inside main."""
    env = Env(rid)
    try:
        main(env)
    except Exception as ex:  # the reader still prints its line
        env.error("reader stopped: %s" % dbc_errtext(ex))
        if not env.sections and not env.nodes and not env.facts: env.ok = False
    emit(env)
    return env


def _cell(v, w=None):
    s = "" if v is None else (v if isinstance(v, str) else json.dumps(v, default=str) if isinstance(v, (dict, list)) else str(v))
    s = s.replace("\n", " ")
    return s if w is None or len(s) <= w else s[:w - 1] + "~"


def render_text(d):
    """the text report for people (DBC_TEXT)"""
    L = ["== %s  (%s, %d ms)" % (d["reader"], "ok" if d["ok"] else "FAILED", d["took_ms"])]
    for s in d.get("sections", []):
        L.append(""); L.append("-- " + s["title"])
        if s["kind"] == "text":
            L.append(s["text"])
        elif s["kind"] == "kv":
            w = max([len(str(i["label"])) for i in s["items"]] + [4])
            for i in s["items"]:
                extra = "" if i.get("state") == "read" else "   [%s%s]" % (i.get("state"), (": " + i["why"]) if i.get("why") else "")
                L.append("%-*s  %s%s" % (w, i["label"], _cell(i.get("value")), extra))
        else:
            cols = s["columns"]; rows = s["rows"]
            ws = []
            for c in cols:
                ws.append(min(max([len(c["label"])] + [len(_cell(r.get(c["key"]))) for r in rows]), 90))
            L.append("  ".join(c["label"].ljust(w) for c, w in zip(cols, ws)).rstrip())
            for r in rows:
                L.append("  ".join(_cell(r.get(c["key"]), w).ljust(w) for c, w in zip(cols, ws)).rstrip())
            if not rows: L.append("(none)")
    g = d.get("graph")
    if g and g.get("edges"):
        L.append(""); L.append("-- wait-for edges")
        for e in g["edges"]:
            L.append("%s --%s--> %s  %s%s" % (e["from"], e["kind"], e["to"], e.get("object", ""),
                                              "" if e.get("since_s") is None else "  (%.1f s)" % e["since_s"]))
    for t in d.get("time", []):
        L.append("time %s %s  (%s)" % (t["bound"], t["ts"], t["source"]))
    if d.get("facts"):
        L.append(""); L.append("-- facts")
        for k, v in d["facts"].items(): L.append("%s: %s" % (k, _cell(v, 400)))
    for f, v in sorted(d.get("fields", {}).items()):
        if v["state"] != "read": L.append("field %s: %s%s" % (f, v["state"], (" (" + v["why"] + ")") if v.get("why") else ""))
    for n in d.get("notes", []): L.append("note: " + n)
    for e in d.get("errors", []): L.append("error: " + e)
    return "\n".join(L) + "\n"


# ------------------------------------------------------------------------------ gdb basics
def ev(expr):
    return gdb.parse_and_eval(expr)


def _inf():
    return gdb.selected_inferior()


def rd(addr, n):
    return bytes(_inf().read_memory(int(addr), int(n)))


def u64(a): return struct.unpack("<Q", rd(a, 8))[0]
def i64(a): return struct.unpack("<q", rd(a, 8))[0]
def u32(a): return struct.unpack("<I", rd(a, 4))[0]
def i32(a): return struct.unpack("<i", rd(a, 4))[0]


def s32(x):
    """low 32 bits of a register as a signed int (an fd in a 64-bit register)"""
    return struct.unpack("<i", struct.pack("<I", int(x) & 0xffffffff))[0]


def s64(x):
    return struct.unpack("<q", struct.pack("<Q", int(x) & 0xffffffffffffffff))[0]


def readable(addr, n=1):
    try:
        rd(addr, n); return True
    except Exception:
        return False


def as_int(v):
    """int of a gdb.Value (pointer, enum, bool, integer), or of a plain int"""
    if isinstance(v, int): return v
    try:
        return int(v)
    except Exception:
        return int(v.cast(gdb.lookup_type("long")))


def cstr(val, max=256):
    """A C string from an address (int), a char* or a char array value; '' for NULL, '?' unreadable."""
    try:
        if isinstance(val, int):
            a = val
        else:
            t = val.type.strip_typedefs()
            if t.code == gdb.TYPE_CODE_ARRAY:
                a = int(val.address); max = min(max, t.sizeof) if t.sizeof else max
            else:
                a = int(val)
    except Exception:
        return "?"
    if not a: return ""
    return read_cstr(rd, a, max)


def read_cstr(read, a, max=256):
    """C string at A through READ(addr, n) → bytes; reads up to each page boundary in turn, so a
    string near the end of a mapping is still read; '?' when nothing is readable."""
    try:
        return read(a, max).split(b"\0", 1)[0].decode("utf-8", "replace")
    except Exception:
        pass
    out = b""; p = a
    while len(out) < max:
        b = None
        n = min(4096 - (p % 4096), max - len(out))
        while n >= 1:   # up to the page boundary first, then smaller pieces at the end of a mapping
            try:
                b = read(p, n); break
            except Exception:
                n //= 2
        if not b: break
        k = b.find(b"\0")
        if k >= 0: return (out + b[:k]).decode("utf-8", "replace")
        out += b; p += len(b)
    return out.decode("utf-8", "replace") if out else "?"


def stdstr(v, max=4096):
    """std::string (libstdc++ / libc++ short and long) without calling into the inferior"""
    try:
        n = int(v["_M_string_length"]); p = int(v["_M_dataplus"]["_M_p"])
        return rd(p, min(n, max)).decode("utf-8", "replace") if n else ""
    except Exception:
        pass
    s = str(v)
    m = re.match(r'^"(.*)"$', s, re.S)
    return m.group(1) if m else s


def sym(addr):
    """nearest symbol of an address ('' when none); works from the ELF symbol table alone"""
    try:
        s = gdb.execute("info symbol 0x%x" % int(addr), to_string=True).strip()
        return "" if s.startswith("No symbol") else s.split(" in section")[0]
    except Exception:
        return ""


# ------------------------------------------------------------------------------ fld
_FLD_OFFS = {}


def _anon(f):
    return not f.name or f.name.startswith("<anonymous")


def field_path(t, name):
    """(byte offset, field type) of NAME in struct T, looking through base classes and anonymous
    unions/structs; None when absent. Bitfields return (offset, type, bitpos, bitsize)."""
    t = t.strip_typedefs()
    if t.code not in (gdb.TYPE_CODE_STRUCT, gdb.TYPE_CODE_UNION): return None
    try:
        fields = t.fields()
    except Exception:
        return None
    for f in fields:
        if f.name == name and not f.is_base_class and not getattr(f, "artificial", False):
            if not hasattr(f, "bitpos"): return None  # static member
            if f.bitsize: return (f.bitpos // 8, f.type, f.bitpos % 8, f.bitsize)
            return (f.bitpos // 8, f.type)
    for f in fields:
        if (f.is_base_class or _anon(f)) and hasattr(f, "bitpos"):
            r = field_path(f.type, name)
            if r: return (f.bitpos // 8 + r[0],) + tuple(r[1:])
    return None


def fldn(val, *names):
    """(field value, name used) of the first of NAMES present in *val (val: struct, reference or
    pointer to struct). Read at its offset, so a whole THD is never materialised. Raises gdb.error
    naming every name tried."""
    v = val
    t = v.type.strip_typedefs()
    if t.code in (gdb.TYPE_CODE_PTR, gdb.TYPE_CODE_REF, getattr(gdb, "TYPE_CODE_RVALUE_REF", -99)):
        if t.code == gdb.TYPE_CODE_PTR and int(v) == 0: raise gdb.error("NULL %s" % t)
        base = int(v) if t.code == gdb.TYPE_CODE_PTR else int(v.referenced_value().address)
        st = t.target().strip_typedefs()
    else:
        st = t
        base = int(v.address) if v.address is not None else None
    for nm in names:
        key = (str(st), nm)
        if key not in _FLD_OFFS: _FLD_OFFS[key] = field_path(st, nm)
        r = _FLD_OFFS[key]
        if r is None: continue
        if base is None or len(r) > 2:  # not in memory, or a bitfield: let gdb do it
            sv = v.dereference() if t.code == gdb.TYPE_CODE_PTR else v
            return sv[nm], nm
        return gdb.Value(base + r[0]).cast(r[1].pointer()).dereference(), nm
    raise gdb.error("no field %s in %s" % ("/".join(names), st))


def fld(val, *names):
    """the field value of the first of NAMES present (see fldn)"""
    return fldn(val, *names)[0]


def fld_int(val, *names, **kw):
    """int of a field (atomics unwrapped); kw default= returns it instead of raising"""
    try:
        return atomic_int(fld(val, *names))
    except Exception:
        if "default" in kw: return kw["default"]
        raise


def has_field(t, name):
    try:
        return field_path(t if not isinstance(t, str) else gdb.lookup_type(t), name) is not None
    except Exception:
        return False


# ------------------------------------------------------------------------------ atomics, chrono
_ATOMIC_INNER = ("_M_i", "_M_base", "_M_b", "_M_p", "__a_", "__a_value", "_Value", "_M_value", "_M_thread", "__id_")


def _raw_int(v):
    t = v.type.strip_typedefs(); n = t.sizeof
    a = int(v.address)
    signed = False
    if t.code in (gdb.TYPE_CODE_INT, gdb.TYPE_CODE_ENUM, gdb.TYPE_CODE_CHAR):
        try:
            signed = bool(t.is_signed)
        except Exception:
            signed = True
    fmt = {1: "b", 2: "h", 4: "i", 8: "q"}.get(n)
    if fmt is None: raise gdb.error("raw read: size %d" % n)
    if not signed: fmt = fmt.upper()
    return struct.unpack("<" + fmt, rd(a, n))[0]


def atomic_enum_text(v):
    """an enum, possibly inside std::atomic, by its enumerator name (B7: "Shutdown state" printed
    the raw atomic struct): SRV_SHUTDOWN_NONE, else the number"""
    for _ in range(4):
        t = v.type.strip_typedefs()
        if t.code == gdb.TYPE_CODE_ENUM:
            return str(v).split("::")[-1]
        if t.code not in (gdb.TYPE_CODE_STRUCT, gdb.TYPE_CODE_UNION): break
        inner = None
        for k in _ATOMIC_INNER:
            if field_path(t, k) is not None:
                inner = v[k]; break
        if inner is None: break
        v = inner
    return str(atomic_int(v))


def atomic_int(v):
    """int of std::atomic<T> (libstdc++/libc++), std::atomic<T*>, plain ints, enums, bools and
    pointers; unknown wrappers are read raw from memory by the value's size."""
    if isinstance(v, int): return v
    for _ in range(4):
        t = v.type.strip_typedefs()
        if t.code in (gdb.TYPE_CODE_INT, gdb.TYPE_CODE_PTR, gdb.TYPE_CODE_ENUM, gdb.TYPE_CODE_BOOL, gdb.TYPE_CODE_CHAR):
            try:
                return int(v)
            except Exception:
                return _raw_int(v)
        if t.code not in (gdb.TYPE_CODE_STRUCT, gdb.TYPE_CODE_UNION): break
        inner = None
        for k in _ATOMIC_INNER:
            if field_path(t, k) is not None:
                inner = v[k]; break
        if inner is None: break
        v = inner
    if v.address is not None and v.type.strip_typedefs().sizeof in (1, 2, 4, 8):
        return _raw_int(v)
    return int(v)


def atomic_ptr(v):
    return atomic_int(v) & 0xffffffffffffffff


def chrono_count(v):
    """the tick count of std::chrono::duration or time_point (libstdc++ __d.__r / __r, libc++
    __d_.__rep_), else the raw signed 64-bit value at the address."""
    for path in (("__d", "__r"), ("__r",), ("__d_", "__rep_"), ("__rep_",)):
        try:
            x = v
            for p in path: x = x[p]
            return int(x)
        except Exception:
            pass
    return struct.unpack("<q", rd(int(v.address), 8))[0]


def chrono_seconds(v, scale=1e-9):
    """seconds of a chrono value whose period is SCALE seconds (default nanoseconds)"""
    return chrono_count(v) * scale


def timespec_seconds(v):
    """struct timespec / timeval value → float seconds"""
    for a, b, k in (("tv_sec", "tv_nsec", 1e-9), ("tv_sec", "tv_usec", 1e-6)):
        try:
            return int(v[a]) + int(v[b]) * k
        except Exception:
            pass
    raise gdb.error("not a timespec/timeval")


# ------------------------------------------------------------------------------ core path, program
def core_path():
    """path of the core gdb has open (gdb 17: inferior.corefile; older: 'info files', memoised per
    inferior, pid and program since its output is long on a big server)"""
    try:
        cf = gdb.selected_inferior().corefile  # gdb 17+
        if cf is not None: return cf.filename
    except Exception:
        pass
    m = sys.modules.get("__main__")
    memo = getattr(m, "_DBC_CORE_PATHS", None)
    if memo is None:
        memo = {}
        try: setattr(m, "_DBC_CORE_PATHS", memo)
        except Exception: pass
    try:
        inf = gdb.selected_inferior(); key = (inf.num, inf.pid, program_path())
    except Exception:
        key = None
    if key is not None and key in memo: return memo[key]
    try:
        out = gdb.execute("info files", to_string=True)
    except Exception:
        return None
    mm = re.search(r"Local core dump file:\s*`([^']+)'", out)
    p = mm.group(1) if mm else None
    if key is not None and p: memo[key] = p
    return p


def program_path():
    try:
        p = gdb.current_progspace().filename
        if p: return p
    except Exception:
        pass
    try:
        return gdb.objfiles()[0].filename
    except Exception:
        return None


# ------------------------------------------------------------------------------ static symbols (.symtab fallback)
def elf_sections(data_or_file):
    """[(name, sh_type, sh_addr, sh_offset, sh_size, sh_link, sh_entsize)] of a 64-bit LE ELF"""
    f = data_or_file
    f.seek(0); h = f.read(64)
    if h[:4] != b"\x7fELF" or h[4] != 2: raise ValueError("not a 64-bit ELF")
    shoff = struct.unpack_from("<Q", h, 0x28)[0]
    shentsize, shnum, shstrndx = struct.unpack_from("<HHH", h, 0x3A)
    f.seek(shoff); sh = f.read(shentsize * shnum)
    secs = []
    for i in range(shnum):
        nm, ty, flags, addr, off, size, link, info, align, ent = struct.unpack_from("<IIQQQQIIQQ", sh, i * shentsize)
        secs.append([nm, ty, addr, off, size, link, ent])
    if shstrndx < len(secs):
        s = secs[shstrndx]; f.seek(s[3]); strs = f.read(s[4])
        for x in secs:
            e = strs.find(b"\0", x[0]); x[0] = strs[x[0]:e].decode("ascii", "replace")
    return [tuple(x) for x in secs]


def mangled_candidates(name):
    """symbol-table spellings a C/C++ static variable NAME may have: plain, _ZL<len>name (file
    static), _ZN…E (namespaced), each optionally with .lto_priv.N / .N suffixes."""
    parts = [p for p in name.split("::") if p]
    c = [name]
    if len(parts) == 1:
        c.append("_ZL%d%s" % (len(name), name))
    else:
        inner = "".join("%d%s" % (len(p), p) for p in parts)
        c += ["_ZN%sE" % inner, "_ZNL%sE" % inner, "_ZL%sE" % inner]
    return c


def symtab_find(f, names, want_suffix=True):
    """{symbol name: st_value} for symbols in .symtab/.dynsym of the open ELF file F whose name is
    one of NAMES or NAME.lto_priv.N / NAME.N. Searches the string table first, so a 2 GB debug
    file costs one read of .strtab and .symtab, not a full parse."""
    secs = elf_sections(f)
    out = {}
    # no leading NUL required: the linker tail-merges string tables, so st_name may point into the
    # middle of a longer string ("…sync_wait_array\0" serves "sync_wait_array" too)
    pat = re.compile(b"(?=(" + b"|".join(re.escape(n.encode()) for n in names) + b")((?:\\.lto_priv)?(?:\\.[0-9]+)*)\0)")
    for s in secs:
        if s[1] not in (2, 11):  # SHT_SYMTAB, SHT_DYNSYM
            continue
        strsec = secs[s[5]]
        f.seek(strsec[3]); strs = f.read(strsec[4])
        offs = {}
        for m in pat.finditer(strs):
            if m.group(2) and not want_suffix: continue
            offs[m.start()] = (m.group(1) + m.group(2)).decode()
        if not offs: continue
        f.seek(s[3]); tab = f.read(s[4]); ent = s[6] or 24
        for i in range(0, len(tab) - ent + 1, ent):
            st_name, st_info, st_other, st_shndx, st_value, st_size = struct.unpack_from("<IBBHQQ", tab, i)
            if st_name in offs and st_shndx != 0 and st_value:
                out.setdefault(offs[st_name], st_value)
    return out, secs


def _text_runtime_starts():
    """{objfile path: runtime start of its .text} from 'info files' (the core's mapping)"""
    res = {}
    try:
        out = gdb.execute("info files", to_string=True)
    except Exception:
        return res
    exe = program_path()
    for m in re.finditer(r"0x([0-9a-f]+) - 0x[0-9a-f]+ is \.text(?: in (\S+))?", out):
        res.setdefault(m.group(2) or exe, int(m.group(1), 16))
    return res


def sym_addr(name, objfile=None):
    """runtime address of a static symbol NAME taken from the ELF .symtab of the debug file (or the
    binary), with NAME.lto_priv.N and _ZL<n>NAME spellings; None when not found. For statics whose
    debug information has no location ('optimized out') or that gdb does not resolve by plain name
    without debuginfo. Bias = runtime .text start − the file's .text address."""
    cache = dbc_cache().setdefault("sym_addr", {})
    if (name, objfile) in cache: return cache[(name, objfile)]
    cands = mangled_candidates(name)
    c = dbc_cache()
    if "text_starts" not in c: c["text_starts"] = _text_runtime_starts()
    starts = c["text_starts"]
    files = []
    for o in gdb.objfiles():
        owner = getattr(o, "owner", None)
        real = owner.filename if owner is not None else o.filename
        if objfile and objfile not in (real or "") and objfile not in (o.filename or ""): continue
        if o.filename: files.append((o.filename, real))
    found = None
    for fn, real in files:
        try:
            with open(fn, "rb") as f:
                hits, secs = symtab_find(f, cands)
                if not hits: continue
                best = None
                for c in cands:  # prefer the plain spelling, then the lowest suffix
                    ks = sorted(k for k in hits if k == c or k.startswith(c + "."))
                    if ks: best = ks[0]; break
                if best is None: continue
                text = [s for s in secs if s[0] == ".text"]
                rt = starts.get(real)
                bias = (rt - text[0][2]) if (rt is not None and text) else 0
                found = hits[best] + bias
                break
        except Exception:
            continue
    cache[(name, objfile)] = found
    return found


def static_var(name, type_name=None):
    """gdb.Value of a global/static variable: by name, and when gdb says 'optimized out' or does not
    know it, from sym_addr() with the type from the debug info (or TYPE_NAME). Returns (value, how)."""
    v = None
    try:
        v = ev(name)
        if not v.is_optimized_out:
            return v, "by name"
    except gdb.error:
        v = None
    a = sym_addr(name)
    if a is None: raise gdb.error("%s: %s and not in the symbol table" % (name, "optimized out" if v is not None else "no symbol"))
    t = None
    if type_name:
        t = gdb.lookup_type(type_name)
    elif v is not None:
        t = v.type
    else:
        try:
            s = gdb.lookup_static_symbol(name) or gdb.lookup_global_symbol(name)
            t = s.type if s is not None else None
        except Exception:
            t = None
    if t is None: raise gdb.error("%s at 0x%x: type unknown (needs debuginfo)" % (name, a))
    return gdb.Value(a).cast(t.pointer()).dereference(), "symtab 0x%x" % a


def writer_at():
    """the DBCanvas core writer's wall clock at the stop (epoch seconds), or None: the exact "now"
    of a live core. From the core facts (DBC_CORE_FACTS, written by the analysis client's core
    check from the writer's note), else from the note itself when elfcore is inlined."""
    try:
        p = dbc_flag("DBC_CORE_FACTS")
        if not p and gdb is not None:
            v = gdb.convenience_variable("dbc_core_facts")
            p = v.string() if v is not None else None
        if p and os.path.exists(str(p)):
            with open(str(p)) as f:
                w = (json.load(f) or {}).get("writer") or {}
            if w.get("at"):
                return float(w["at"])
    except Exception:
        pass
    ci = globals().get("core_info")
    if ci is not None:
        try:
            m = ci().get("dbcanvas") or {}
            if m.get("at"):
                return float(m["at"])
        except Exception:
            pass
    return None
