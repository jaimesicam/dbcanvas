# galera.sessions: each session's wsrep side (THD::m_wsrep_client_state): local or applier (high priority), TOI or
# RSU; client and transaction state; its write-set seqno, what it depends on and where it came from; BF-abort
# marks; what each applier applies and its slot in the apply and commit monitors.
# Graph: sessions waiting for replication/certification (or flow control) and for commit order.
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' [-ex 'py DBC_TEXT=1'] -x sessions.py /usr/sbin/mysqld CORE
# Needs mysqld debuginfo; the monitor slots and flow control also need the Galera debug file.
# @@LIB@@
# >>> galera common (source: galera/_galera.py; each galera reader carries an identical copy,
# test_galera.py checks it and `GALERA_SYNC=1 python3 test_galera.py` rewrites the copies)
# Uses _lib (inlined above at # @@LIB@@): base (Env, run_reader, fld, cstr, sym_addr, core_path, _inf), mask, beside.
# Path in (PXC 8.x, wsrep API 26): Wsrep_server_state::m_instance -> provider_ -> wsrep_->ctx
# (galera::ReplicatorSMM) -> gcs_.conn_ (gcs_conn) -> core -> backend.conn (GCommConn) -> tp_ (gcomm::PC)
# Verified on PXC 8.4.13-13.1 / Galera 4.29 / gdb 17.2 aarch64 (lab coredump-lab-2026-12-19/pxc).
import datetime as _dt
import os as _os
import re as _re
import struct as _struct
try:
    import gdb
except ImportError:
    gdb = None

GALERA_DEBUG_WHY = ("needs the Galera debug file (libgalera_smm.so-<build>.debug, shipped inside "
                    "percona-xtradb-cluster-server-debuginfo)")
NIL_UUID = "00000000-0000-0000-0000-000000000000"
# gcomm::ViewType, as gvwstate.dat writes it
V_TYPES = {-1: "V_NONE", 0: "V_REG", 1: "V_TRANS", 2: "V_NON_PRIM", 3: "V_PRIM"}
V_NUM = dict((v, k) for k, v in V_TYPES.items())

STATE_NAMES = {
    # wsrep-lib server_state::state_
    "server": {"s_disconnected": "Disconnected", "s_initializing": "Initializing", "s_initialized": "Initialized",
               "s_connected": "Connected (not in a primary component)", "s_joiner": "Joiner", "s_joined": "Joined",
               "s_donor": "Donor/Desynced", "s_synced": "Synced", "s_disconnecting": "Disconnecting"},
    # galera::ReplicatorSMM state_ (FSM)
    "repl": {"S_DESTROYED": "destroyed", "S_CLOSED": "closed", "S_CONNECTED": "connected, not in a primary component",
             "S_JOINING": "joining", "S_JOINED": "joined", "S_SYNCED": "synced", "S_DONOR": "donor"},
    # gcs_conn.state
    "gcs_conn": {"GCS_CONN_SYNCED": "Synced", "GCS_CONN_JOINED": "Joined", "GCS_CONN_DONOR": "Donor",
                 "GCS_CONN_JOINER": "Joiner", "GCS_CONN_PRIMARY": "Primary (not yet joined)",
                 "GCS_CONN_OPEN": "Open (non-Primary)", "GCS_CONN_CLOSED": "Closed", "GCS_CONN_DESTROYED": "Destroyed"},
    # gcs_node status
    "gcs_node": {"GCS_NODE_STATE_NON_PRIM": "non-Primary", "GCS_NODE_STATE_PRIM": "Primary",
                 "GCS_NODE_STATE_JOINER": "Joiner", "GCS_NODE_STATE_DONOR": "Donor", "GCS_NODE_STATE_JOINED": "Joined",
                 "GCS_NODE_STATE_SYNCED": "Synced"},
    "evs": {"S_CLOSED": "closed", "S_JOINING": "joining", "S_LEAVING": "leaving", "S_GATHER": "gather (membership change)",
            "S_INSTALL": "install (agreeing on a view)", "S_OPERATIONAL": "operational"},
    "pc": {"S_CLOSED": "closed", "S_STATES_EXCH": "exchanging states", "S_INSTALL": "installing", "S_PRIM": "Primary",
           "S_TRANS": "transitional", "S_NON_PRIM": "non-Primary"},
    "gmcast": {"S_INIT": "init", "S_HANDSHAKE_SENT": "handshake sent", "S_HANDSHAKE_WAIT": "handshake wait (reconnecting)",
               "S_HANDSHAKE_RESPONSE_SENT": "handshake response sent", "S_OK": "up", "S_FAILED": "failed", "S_CLOSED": "closed"},
    "client_mode": {"m_undefined": "-", "m_local": "local", "m_high_priority": "applier", "m_toi": "TOI",
                    "m_rsu": "RSU", "m_nbo": "NBO"},
    "trx": {"s_executing": "executing", "s_preparing": "preparing", "s_certifying": "replicating and certifying",
            "s_committing": "committing (waiting for commit order)", "s_ordered_commit": "ordered commit",
            "s_committed": "committed", "s_cert_failed": "certification failed", "s_must_abort": "must abort (BF abort)",
            "s_aborting": "aborting", "s_aborted": "aborted", "s_must_replay": "must replay", "s_replaying": "replaying",
            "s_replayed": "replayed"},
    "slot": {"S_IDLE": "idle", "S_WAITING": "waiting", "S_CANCELED": "canceled", "S_APPLYING": "applying",
             "S_FINISHED": "finished"},
}

MISLEADING = {
    "prim_state": "gcs_group.prim_state is the state recorded when the primary component last formed, not the "
                  "node's state now (it read NON_PRIM on a healthy node); the state now is gcs_group.state / gcs_core.state.",
    "last_seen": "gmcast AddrEntry.last_seen_ is set only at connect (it read 1880 s on a healthy link); last heard "
                 "is the evs node tstamp_ and the link's last receive.",
    "donor_joiner": "gcs nodes[].donor/joiner keep the last state-transfer partner; they do not mean a transfer is running.",
    "cached_string": "cached by the last SHOW STATUS: stale; the live monitor fields are beside it.",
    "grastate_seqno": "seqno -1 is what a running node keeps in grastate.dat (marked unsafe); the real position is "
                      "the commit monitor's last left.",
}


def en(x):
    """enum value -> its last name component (gdb prints ns::Class::S_FOO)"""
    return str(x).split("::")[-1]


def state_name(kind, raw):
    raw = en(raw)
    return STATE_NAMES.get(kind, {}).get(raw, raw)


def uuid_str(b):
    """16 raw bytes -> canonical uuid text (how Galera prints and writes them)"""
    b = bytes(b)
    if len(b) != 16:
        raise ValueError("uuid needs 16 bytes, got %d" % len(b))
    h = b.hex()
    return "%s-%s-%s-%s-%s" % (h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])


def gcomm_short(u):
    """the short form gcomm logs use: 2ede0821-fb91-11f1-b5d5-7b26dac075a3 -> 2ede0821-b5d5"""
    return "%s-%s" % (u[0:8], u[19:23]) if len(u) == 36 else u


def norm_seqno(x):
    """conf ids / seqnos stored unsigned: all ones means -1"""
    x = int(x)
    if x in (0xFFFFFFFF, 0xFFFFFFFFFFFFFFFF):
        return -1
    if x > 0x7FFFFFFFFFFFFFFF:
        return x - (1 << 64)
    return x


def render_gvwstate(my_uuid, vtype, view_uuid, seq, bootstrap, members):
    """gcomm::pc::Proto view -> the text gvwstate.dat holds (members: [(uuid, segment)])"""
    if not isinstance(vtype, int):
        vtype = V_NUM.get(en(vtype), -1)
    lines = ["my_uuid: %s" % my_uuid, "#vwbeg", "view_id: %d %s %d" % (vtype, view_uuid, int(seq)),
             "bootstrap: %d" % (1 if bootstrap else 0)]
    lines += ["member: %s %d" % (u, int(s)) for u, s in members]
    lines.append("#vwend")
    return "\n".join(lines) + "\n"


def parse_gvwstate(text):
    d = {"my_uuid": None, "view_type": None, "view_uuid": None, "seq": None, "bootstrap": None, "members": []}
    for ln in (text or "").splitlines():
        ln = ln.strip()
        if ln.startswith("my_uuid:"):
            d["my_uuid"] = ln.split(":", 1)[1].strip()
        elif ln.startswith("view_id:"):
            p = ln.split(":", 1)[1].split()
            if len(p) >= 3:
                d["view_type"] = V_TYPES.get(int(p[0]), p[0]); d["view_uuid"] = p[1]; d["seq"] = int(p[2])
        elif ln.startswith("bootstrap:"):
            d["bootstrap"] = int(ln.split(":", 1)[1])
        elif ln.startswith("member:"):
            p = ln.split(":", 1)[1].split()
            d["members"].append((p[0], int(p[1]) if len(p) > 1 else 0))
    return d


def compare_gvwstate(mem, disk):
    """[(field, memory, file)] that differ, and one sentence on what it means"""
    diffs = []
    for k in ("my_uuid", "view_type", "view_uuid", "seq", "bootstrap"):
        if mem.get(k) != disk.get(k):
            diffs.append((k, mem.get(k), disk.get(k)))
    mm, dm = sorted(mem.get("members") or []), sorted(disk.get("members") or [])
    if mm != dm:
        diffs.append(("members", ",".join(gcomm_short(u) for u, _ in mm), ",".join(gcomm_short(u) for u, _ in dm)))
    if not diffs:
        return diffs, "memory and gvwstate.dat are identical"
    if mem.get("view_type") != "V_PRIM" and disk.get("view_type") == "V_PRIM":
        return diffs, ("memory holds a %s view (seq %s, %d member(s)) while gvwstate.dat keeps the last Primary view "
                       "(seq %s, %d members): the file is written only for primary views"
                       % (mem.get("view_type"), mem.get("seq"), len(mm), disk.get("seq"), len(dm)))
    if mem.get("my_uuid") != disk.get("my_uuid"):
        return diffs, "the node uuid differs: the file is from another run of this node (uuids change on restart)"
    return diffs, "memory and gvwstate.dat differ"


def parse_grastate(text):
    d = {}
    for ln in (text or "").splitlines():
        if ":" in ln and not ln.lstrip().startswith("#"):
            k, v = ln.split(":", 1)
            d[k.strip()] = v.strip()
    for k in ("seqno", "safe_to_bootstrap"):
        if k in d:
            try: d[k] = int(d[k])
            except ValueError: pass
    return d


def secs_ago(stamp_ns, now_ns):
    """Galera time is CLOCK_MONOTONIC ns; 0 means never. Positive = in the past."""
    if not stamp_ns or now_ns is None:
        return None
    return round((now_ns - stamp_ns) / 1e9, 1)


def fmt_ago(stamp_ns, now_ns):
    if not stamp_ns:
        return "never"
    if now_ns is None:
        return "mono %d ns" % stamp_ns
    s = (now_ns - stamp_ns) / 1e9
    return "%.1f s ago" % s if s >= 0 else "in %.1f s" % -s


def fmt_due(stamp_ns, now_ns):
    """a time something is due (the next reconnect): "in 1.5 s", or "due 1.5 s before the core"
    when it had passed (PXC re-test: "next 1.5 s ago")"""
    if not stamp_ns:
        return "never"
    if now_ns is None:
        return "mono %d ns" % stamp_ns
    s = (stamp_ns - now_ns) / 1e9
    return "in %.1f s" % s if s >= 0 else "due %.1f s before the core" % -s


def dedupe_runs(xs):
    """pure: a history without a state repeated back to back (Connected -> Connected)"""
    out = []
    for x in xs:
        if not out or out[-1] != x: out.append(x)
    return out


def fc_verdict(stop_sent, stop_count, queue_len, upper, lower, paused):
    """(who, sentence): who is 'self', 'others' or None"""
    if stop_sent:
        return "self", ("this node throttles the cluster: its receive queue %d is at or over the upper limit %d "
                        "(it resumes at %d)" % (queue_len, upper, lower))
    if stop_count > 0:
        return "others", ("replication is paused by %d other member(s); which ones is not in this core" % stop_count)
    if paused:
        return "others", "this node's send monitor is paused (flow control), no stop request recorded here"
    return None, "flow control is off"


def fc_state(stop_sent, stop_count, paused):
    """the flow-control headline: on when this node asks (stop_sent_) even before stop_count or the
    send monitor show it (PXC test: "off" beside stop_sent_=1)"""
    if stop_sent:
        return "ON (requested by this node)"
    if stop_count > 0:
        return "ON (requested by %d member(s))" % stop_count
    if paused:
        return "ON (send monitor paused)"
    return "off"


def link_times(state, send_ns, recv_ns, now_ns):
    """(last send, last recv) of a gmcast link: a link that is not up is a reconnect attempt whose
    timestamps are its creation, not traffic (they read "0.0 s ago" for a frozen peer)"""
    if state not in ("S_OK", "up"):
        made = fmt_ago(send_ns or recv_ns, now_ns)
        return ("none: reconnect attempt (link made %s)" % made, "none: reconnect attempt")
    return fmt_ago(send_ns, now_ns), fmt_ago(recv_ns, now_ns)


def quorum_text(primary, act_id, conf_id, cur_conf):
    """the quorum record; marked stale when it is from an earlier configuration than the current one"""
    t = "primary=%s act_id=%d conf_id=%d" % (primary, act_id, conf_id)
    if cur_conf is not None and conf_id != cur_conf and conf_id >= 0:
        t += " (stale: from the formation at conf id %d; the configuration now is %d)" % (conf_id, cur_conf)
    return t


def plausible_count(v, limit=10000000):
    """a monitor statistic that can be shown, or None (uninitialised or mis-read: 1227612908 windows)"""
    try:
        v = float(v)
    except Exception:
        return None
    if v != v or v < 0 or v >= limit:
        return None
    return int(v) if v == int(v) else round(v, 3)


def member_lag(act_id, nodes):
    """nodes: [{'name','last_applied',...}] -> same dicts with 'lag' = group act_id - last_applied (None if unknown)"""
    out = []
    for n in nodes:
        m = dict(n)
        la = n.get("last_applied")
        m["lag"] = (act_id - la) if (la is not None and la > 0 and act_id is not None and act_id >= la) else None
        out.append(m)
    return out


def utc_text(us, digits=6):
    t = _dt.datetime.fromtimestamp(us / 1e6, _dt.timezone.utc)
    s = t.strftime("%Y-%m-%dT%H:%M:%S.%f")
    return s[:20 + digits] + "Z" if digits else s[:19] + "Z"


_WSREP_KINDS = [
    ("non-primary", _re.compile(r"non-primary view|Received NON-PRIMARY|primary = no|status: non-primary", _re.I)),
    ("view", _re.compile(r"Current view of cluster|New COMPONENT|View:\s+id:|Quorum results", _re.I)),
    ("suspect", _re.compile(r"suspect", _re.I)),
    ("inactive", _re.compile(r"inactive|forgetting|evict", _re.I)),
    ("link", _re.compile(r"timed out|reconnecting|connection established|connection to peer|declaring .* stable", _re.I)),
    ("state", _re.compile(r"Shifting|Server status change|synced with group", _re.I)),
    ("transfer", _re.compile(r"State transfer|IST |SST|donor|joiner", _re.I)),
    ("flow", _re.compile(r"Flow-control|flow control", _re.I)),
    ("inconsistency", _re.compile(r"inconsisten|vote|Failed to apply", _re.I)),
]


def classify_wsrep(subsys, msg):
    """kind of a cluster event, or None for a line that is not one"""
    if not ("Galera" in (subsys or "") or "WSREP" in (subsys or "") or "WSREP" in msg or "Galera" in msg
            or "wsrep" in msg.lower() or "gcomm" in msg or "evs::" in msg):
        return None
    if _CONFIG_DUMP.search(msg):
        return None
    for k, rx in _WSREP_KINDS:
        if rx.search(msg):
            return k
    return None


# the provider options printed at startup ("Passing config to GCS: base_dir = …; pc.wait_prim = …;
# evs.inactive_timeout = …") name every option, not an event (PXC test: a healthy node read as
# "non-Primary since <startup>")
_CONFIG_DUMP = _re.compile(r"Passing config to GCS|Provider options|wsrep_provider_options|^\s*[\w.]+ = [^;]*;\s*[\w.]+ = ", _re.I)


_VIEW_RX = _re.compile(r"view_id\((\w+),([0-9a-f]{8}-[0-9a-f]{4}),(\d+)\)")


def episode(ev, gap_s=10, window_s=120):
    """the last cluster change: the newest non-Primary/view event and the burst of events that led to it
    (no gap over gap_s, at most window_s).
    ev: [(ts_us, subsys, msg, kind)] sorted by time"""
    key = [i for i, x in enumerate(ev) if x[3] in ("non-primary", "view")]
    if not key:
        return None
    last = key[-1]; t_end = ev[last][0]
    first = last
    while (first > 0 and ev[first][0] - ev[first - 1][0] <= gap_s * 1e6
           and t_end - ev[first - 1][0] <= window_s * 1e6):
        first -= 1
    return [x for x in ev[first:last + 1] if x[3] in ("suspect", "inactive", "non-primary", "view", "state", "link")]


def anchor_wall(rows, prev_views, now_ns):
    """Align Galera's monotonic clock with the error log's UTC clock on one shared event: the newest evs
    previous view (stamped when it was left, monotonic) against the last log line that names the same view id.
    rows: [(ts_us, subsys, msg)]; prev_views: [(type, uuid, seq, stamp_ns)]. -> dict or None"""
    if not prev_views or now_ns is None:
        return None
    for vt, vu, seq, stamp in sorted(prev_views, key=lambda v: -v[3]):
        short = gcomm_short(vu)
        last = None
        for ts, sub, msg in rows:
            for m in _VIEW_RX.finditer(msg):
                if m.group(2) == short and int(m.group(3)) == int(seq):
                    last = ts
        if last is not None:
            now_us = last + (now_ns - stamp) / 1000.0
            return {"view": "%s:%d" % (short, int(seq)), "left_at_utc_us": last, "left_ago_s": round((now_ns - stamp) / 1e9, 1),
                    "now_utc_us": int(now_us)}
    return None


def pt_load_has_bytes(f, addr):
    """ELF64 core file object: True if a PT_LOAD with file bytes covers addr, False if the covering PT_LOAD
    has filesz 0 (not dumped: e.g. MAP_SHARED file mappings like galera.cache), None if no segment covers it"""
    f.seek(0)
    h = f.read(64)
    if h[:4] != b"\x7fELF" or h[4] != 2:
        return None
    end = "<" if h[5] == 1 else ">"
    phoff, = _struct.unpack_from(end + "Q", h, 0x20)
    phsz, phn = _struct.unpack_from(end + "HH", h, 0x36)
    f.seek(phoff)
    ph = f.read(phsz * phn)
    for i in range(phn):
        ty, fl, off, va, pa, fsz, msz, al = _struct.unpack_from(end + "IIQQQQQQ", ph, i * phsz)
        if ty == 1 and va <= addr < va + msz:
            return fsz > 0 and addr < va + fsz
    return None


def kv(label, value, state="read", why=None):
    d = {"label": label, "value": "" if value is None else str(value), "state": state}
    if why:
        d["why"] = why
    return d


def part(env, name, fn):
    """run one part of a reader; a failure is recorded and the rest goes on. -> fn() or None"""
    try:
        return fn()
    except Exception as e:      # gdb.error, MemoryError, a missing field on another version
        env.error("%s: %s" % (name, str(e)[:300]))
        return None


# ---- gdb side ----

def gint(v):
    """int of a scalar, std::atomic (_M_i) or gu::Atomic (i_)"""
    t = v.type.strip_typedefs()
    if t.code == gdb.TYPE_CODE_STRUCT:
        for k in ("_M_i", "i_", "_M_base"):
            try:
                return gint(v[k])
            except gdb.error:
                pass
    return int(v)


def sstr(v, cap=4096):
    """std::string (libstdc++ cxx11 ABI)"""
    n = int(v["_M_string_length"])
    if n <= 0:
        return ""
    return v["_M_dataplus"]["_M_p"].string(length=min(n, cap), errors="replace")


def carr(v, n=None):
    """char array member -> str"""
    n = n or v.type.strip_typedefs().sizeof
    return bytes(_inf().read_memory(int(v.address), n)).split(b"\0")[0].decode("latin1")


def printable_or_empty(s):
    """a text buffer the server filled, or "" for one it never wrote (the event scheduler's
    wsrep_info read "=\\302\\211\\303\\274%": uninitialised bytes)"""
    if not s or any(not (32 <= ord(c) < 127) for c in s):
        return ""
    return s


def vec(v):
    b = v["_M_impl"]["_M_start"]; e = v["_M_impl"]["_M_finish"]
    return (int(e - b) if int(b) else 0), b


def rbtree(m, limit=10000):
    """std::map/set/multimap -> value_type gdb.Values, in order"""
    t = m.type.strip_typedefs()
    impl = m["_M_t"]["_M_impl"]
    n = int(impl["_M_node_count"])
    hdr = impl["_M_header"]
    try:
        vt = gdb.lookup_type(t.name + "::value_type").strip_typedefs()
    except Exception:
        k = t.template_argument(0)
        try: vt = gdb.lookup_type("std::pair<%s const, %s>" % (k, t.template_argument(1)))
        except Exception: vt = k
    base = hdr.type.sizeof
    node = hdr["_M_left"]; hp = int(hdr.address); c = 0
    while int(node) != hp and c < min(n, limit):
        yield gdb.Value(int(node) + base).cast(vt.pointer()).dereference()
        c += 1
        if int(node["_M_right"]):
            node = node["_M_right"]
            while int(node["_M_left"]): node = node["_M_left"]
        else:
            p = node["_M_parent"]
            while int(node) == int(p["_M_right"]):
                node = p; p = p["_M_parent"]
            if int(node["_M_right"]) != int(p): node = p


def gmap(m):
    """gcomm::Map / MapBase wrap a std::map in map_"""
    try:
        return rbtree(m["map_"])
    except gdb.error:
        return rbtree(m)


def mapsize(m):
    try:
        m = m["map_"]
    except gdb.error:
        pass
    return int(m["_M_t"]["_M_impl"]["_M_node_count"])


def uuid(v):
    return uuid_str(_inf().read_memory(int(v.address), 16))


def uptr(v):
    """unique_ptr / shared_ptr -> raw pointer"""
    t = str(v.type.strip_typedefs())
    if "shared_ptr" in t:
        return v["_M_ptr"]
    x = v["_M_t"]
    try: x = x["_M_t"]
    except Exception: pass
    for _ in range(6):
        try: return x["_M_head_impl"]
        except Exception: pass
        nxt = None
        for f in [f for f in x.type.strip_typedefs().fields() if f.is_base_class]:
            if "_Head_base" in str(f.type) or "_Tuple_impl" in str(f.type):
                nxt = x.cast(f.type)
                if "_Head_base" in str(f.type):
                    try: return nxt["_M_head_impl"]
                    except Exception: pass
        if nxt is None: break
        x = nxt
    raise gdb.error("cannot unwrap " + t)


def stamp(d):
    """gu::datetime::Date -> monotonic ns"""
    try:
        return int(d["utc"])
    except gdb.error:
        return int(d)


def galera_objs():
    """{'ss','repl','conn','core','gcomm','pc', 'why': {key: reason}}: each part on its own"""
    o = {"why": {}}
    try:
        ss = gdb.parse_and_eval("Wsrep_server_state::m_instance").cast(gdb.lookup_type("wsrep::server_state").pointer())
        if int(ss):
            o["ss"] = ss
        else:
            o["why"]["ss"] = "Wsrep_server_state::m_instance is null (wsrep not started)"
    except gdb.error as e:
        o["why"]["ss"] = "wsrep-lib server_state not readable (needs mysqld debuginfo, PXC 8.x): %s" % e
        return o
    try:
        p = uptr(o["ss"]["provider_"])
        if not int(p):
            o["why"]["repl"] = "no wsrep provider loaded (wsrep_provider=none?)"
            return o
        wt = p.cast(gdb.lookup_type("wsrep::wsrep_provider_v26").pointer())["wsrep_"]
        o["wsrep_t"] = wt
        o["repl"] = wt["ctx"].cast(gdb.lookup_type("galera::ReplicatorSMM").pointer())
    except gdb.error as e:
        o["why"]["repl"] = "Galera provider not readable: %s; %s" % (e, GALERA_DEBUG_WHY)
        return o
    for key, step in (("conn", lambda: o["repl"]["gcs_"]["conn_"]),
                      ("core", lambda: o["conn"]["core"]),
                      ("gcomm", lambda: o["core"]["backend"]["conn"].cast(gdb.lookup_type("GCommConn").pointer())),
                      ("pc", lambda: o["gcomm"]["tp_"].cast(gdb.lookup_type("gcomm::PC").pointer()))):
        try:
            v = step()
            if not int(v):
                o["why"][key] = "%s is null (not connected)" % key
                break
            o[key] = v
        except gdb.error as e:
            o["why"][key] = "%s: %s" % (key, e)
            break
    return o


def galera_missing(env, o, need):
    """record why a needed part is missing; True when the reader cannot go on"""
    for k in need:
        if k not in o:
            why = o["why"].get(k) or next(iter(o["why"].values()), "not reachable")
            env.error("%s: %s" % (k, why))
            return True
    return False


def gnow(o):
    """'now' on Galera's clock (CLOCK_MONOTONIC ns): the newest of evs last_inactive_check_ (refreshed every 0.5 s),
    the evs per-node last-heard stamps and the gmcast per-link receive stamps. -> (ns, source) or (None, why)"""
    c = []
    try:
        evs = o["pc"]["evs_"]
        c.append((stamp(evs["last_inactive_check_"]), "evs last inactivity check"))
        for e in gmap(evs["known_"]):
            c.append((stamp(e["second"]["tstamp_"]), "evs node last heard"))
        for e in gmap(o["pc"]["gmcast_"]["proto_map_"].dereference()):
            p = e["second"].dereference()
            try: c.append((stamp(p["recv_tstamp_"]), "gmcast link last receive"))
            except gdb.error: c.append((stamp(p["tstamp_"]), "gmcast link stamp"))
    except Exception as e:
        if not c:
            return None, str(e)
    return max(c)


def gview(v):
    """gcomm::View -> dict"""
    vid = v["view_id_"]
    d = {"type": en(vid["type_"]), "uuid": uuid(vid["uuid_"]), "seq": int(vid["seq_"]), "bootstrap": bool(v["bootstrap_"])}
    for lst in ("members_", "joined_", "left_", "partitioned_"):
        out = []
        for e in gmap(v[lst]):
            seg = 0
            try: seg = int(e["second"]["segment_"])
            except gdb.error: pass
            out.append((uuid(e["first"]), seg))
        d[lst.rstrip("_")] = out
    return d


def gview_line(d):
    s = "%s %s:%d" % (d["type"], gcomm_short(d["uuid"]), d["seq"])
    for k in ("members", "joined", "left", "partitioned"):
        if d.get(k) or k == "members":
            s += "  %s=%s" % (k, ",".join(gcomm_short(u) for u, _ in d[k]))
    return s


def wsrep_view(v):
    """wsrep::view (wsrep-lib) -> dict"""
    n, b = vec(v["members_"])
    return {"status": en(v["status_"]), "seqno": norm_seqno(v["view_seqno_"]["seqno_"]),
            "state_id": "%s:%d" % (uuid(v["state_id_"]["id_"]), norm_seqno(v["state_id_"]["seqno_"]["seqno_"])),
            "own_index": int(v["own_index_"]), "protocol": int(v["protocol_version_"]),
            "capabilities": int(v["capabilities_"]),
            "members": [{"uuid": uuid(b[i]["id_"]), "name": sstr(b[i]["name_"]), "address": sstr(b[i]["incoming_"])}
                        for i in range(n)]}


def uuid_names(o):
    """gcomm/wsrep node uuid -> {'name','address'} from what wsrep-lib and gcs know"""
    m = {}
    if "ss" in o:
        for vn in ("previous_primary_view_", "current_view_"):
            try:
                for x in wsrep_view(o["ss"][vn])["members"]:
                    m[x["uuid"]] = {"name": x["name"], "address": x["address"]}
            except gdb.error:
                pass
    if "core" in o:
        try:
            g = o["core"]["group"]
            for i in range(int(g["num"])):
                n = g["nodes"][i]
                m[carr(n["id"], 37)] = {"name": n["name"].string(), "address": n["inc_addr"].string()}
        except gdb.error:
            pass
    return m


def beside_file(name):
    d = beside_dir()
    if not d:
        return None, "no beside-the-core directory (DBC_BESIDE)"
    for p in (_os.path.join(d, name), _os.path.join(d, "var/lib/mysql", name), _os.path.join(d, "mysql", name)):
        if _os.path.isfile(p):
            with open(p, "r", errors="replace") as f:
                return f.read(), p
    return None, "%s not collected beside the core" % name


def fallback_globals():
    """mysqld's cached wsrep status globals: readable from ELF symbols with a cast, no Galera debuginfo"""
    out = {}
    for key, exprs, kind in (("cluster_status", ["(char*)wsrep_cluster_status"], "s"),
                             ("cluster_conf_id", ["(long)wsrep_cluster_conf_id"], "i"),
                             ("cluster_state_uuid", ["(char*)wsrep_cluster_state_uuid"], "s"),
                             ("cluster_size", ["wsrep_cluster_size", "(long)wsrep_cluster_size"], "i"),
                             ("local_index", ["wsrep_local_index", "(long)wsrep_local_index"], "i"),
                             ("ready", ["wsrep_ready", "(char)wsrep_ready"], "i"),
                             ("provider_name", ["(char*)wsrep_provider_name"], "s"),
                             ("provider_version", ["(char*)wsrep_provider_version"], "s")):
        for x in exprs:
            try:
                v = gdb.parse_and_eval(x)
                out[key] = cstr(v, 256) if kind == "s" else norm_seqno(int(v))
                break
            except (gdb.error, gdb.MemoryError, UnicodeDecodeError, ValueError):
                continue
    return out


def add_fallback(env, read_before=False, title="Cached wsrep status globals (no Galera debug information)"):
    """the fallback panel; returns the globals read (may be empty: then, with nothing read before, ok=false)"""
    g = fallback_globals()
    if not g and not read_before:
        env.ok = False
        env.error("no wsrep status global readable: not a PXC/Galera mysqld, or not its binary")
    items = []
    for k, label in (("cluster_status", "wsrep_cluster_status"), ("cluster_conf_id", "wsrep_cluster_conf_id"),
                     ("cluster_state_uuid", "wsrep_cluster_state_uuid"), ("cluster_size", "wsrep_cluster_size"),
                     ("local_index", "wsrep_local_index"), ("ready", "wsrep_ready"),
                     ("provider_name", "wsrep_provider_name"), ("provider_version", "wsrep_provider_version")):
        if k in g:
            items.append({"label": label, "value": str(g[k]), "state": "read",
                          "why": "mysqld global, as of the last status update / view change"})
        else:
            items.append({"label": label, "value": "", "state": "absent", "why": "symbol not readable in this core"})
    env.section_kv(title, items)
    env.note("The rest of this panel %s." % GALERA_DEBUG_WHY)
    return g
# <<< galera common

RID = "galera.sessions"
FC_NODE = "obj:galera flow control"
UNDEF = (-1, 0xFFFFFFFFFFFFFFFF)


def all_thds():
    mgr = gdb.parse_and_eval("Global_THD_manager::thd_manager")
    THDpp = gdb.lookup_type("THD").pointer().pointer()
    lst = mgr["thd_list"]
    lo, hi = lst.type.strip_typedefs().range()
    for p in range(lo, hi + 1):
        arr = lst[p]; isz = int(arr["m_inline_size"])
        if isz >= 0:
            n = isz; base = arr["m_buff"].address.cast(THDpp)
        else:
            n = int(arr["m_ext"]["m_alloced_size"]); base = arr["m_ext"]["m_array_ptr"]
        for i in range(n):
            if int(base[i]):
                yield base[i].dereference()


def slot_state(r, mon, s):
    """state of seqno s in a Galera monitor, or None when s is not in flight there"""
    M = r[mon]
    le, ll = gint(M["last_entered_"]), gint(M["last_left_"])
    if s <= ll:
        return "S_FINISHED"
    if s > le:
        return None
    return en(fld(M["process_"][s & 0xFFFF], "state_", "state"))


def one(t, names):
    q = t["m_query_string"]
    qs = q["str"].string(length=min(int(q["length"]), 200)) if int(q["str"]) else ""
    pi = t["m_proc_info"]
    row = {"id": int(t["m_thread_id"]), "proc": (pi.string(length=100).split("\0")[0] if int(pi) else ""),
           "query": mask_sql(qs)}
    cs = t["m_wsrep_client_state"]
    trx = cs["transaction_"]; meta = trx["ws_meta_"]
    row["mode_raw"] = en(cs["mode_"])
    row["mode"] = state_name("client_mode", row["mode_raw"])
    row["client"] = en(cs["state_"])
    row["trx_raw"] = en(trx["state_"])
    row["trx"] = state_name("trx", row["trx_raw"])
    tid = int(trx["id_"]["id_"])
    row["trx_id"] = "" if tid in UNDEF else tid
    s = norm_seqno(meta["gtid_"]["seqno_"]["seqno_"])
    row["seqno"] = s if s > 0 else ""
    d = norm_seqno(meta["depends_on_"]["seqno_"])
    row["depends_on"] = d if d > 0 else ""
    src = uuid(meta["stid_"]["server_id_"])
    if src != NIL_UUID:
        row["source"] = "%s:%d" % (names.get(src, {}).get("name") or gcomm_short(src), int(meta["stid_"]["transaction_id_"]["id_"]))
    else:
        row["source"] = ""
    bf = []
    if row["trx_raw"] in ("s_must_abort", "s_aborting", "s_must_replay", "s_replaying"):
        bf.append("BF-aborted (was %s)" % state_name("trx", trx["bf_abort_state_"]))
        try:
            bs = norm_seqno(trx["bf_seqno_"]["seqno_"])
            if bs > 0: bf.append("by seqno %d" % bs)
        except gdb.error:
            pass
    if row["mode_raw"] == "m_toi":
        try: bf.append("TOI seqno %d" % norm_seqno(cs["toi_meta_"]["gtid_"]["seqno_"]["seqno_"]))
        except gdb.error: pass
    row["bf"] = " ".join(bf)
    try:
        row["info"] = printable_or_empty(carr(t["wsrep_info"], 128))
    except gdb.error:
        row["info"] = ""
    return row


def main(env):
    o = galera_objs()
    names = uuid_names(o) if "ss" in o else {}
    r = o.get("repl")
    rows, errs = [], 0
    try:
        thds = list(all_thds())
    except gdb.error as e:
        env.error("THD list not readable (needs mysqld debuginfo): %s" % e)
        add_fallback(env)
        return
    for t in thds:
        try:
            rows.append(one(t, names))
        except Exception as e:
            errs += 1
            if errs <= 3: env.error("session: %s" % str(e)[:200])
    if r is None:
        env.note("Monitor slots and flow control: %s" % (o["why"].get("repl") or GALERA_DEBUG_WHY))
    holders = {}
    for x in rows:
        if x["seqno"]:
            holders.setdefault(x["seqno"], x["id"])
            if r is not None:
                sl = []
                for mon, label in (("apply_monitor_", "apply"), ("commit_monitor_", "commit")):
                    try:
                        st = slot_state(r, mon, x["seqno"])
                        if st: sl.append("%s %s" % (label, state_name("slot", st)))
                    except Exception as e:
                        sl.append("%s ?" % label)
                x["slots"] = ", ".join(sl)
    env.section_table("Sessions, wsrep side", [
        ("id", "Id"), ("mode", "Mode"), ("trx", "Transaction"), ("client", "Client state"), ("seqno", "Seqno"),
        ("depends_on", "Depends on"), ("source", "Source"), ("slots", "Monitor slots"), ("bf", "BF / TOI"),
        ("info", "wsrep info"), ("proc", "State"), ("query", "Query")], rows)
    # graph
    fc_paused = fc_self = False; me_addr = None; me_name = "this node"
    if r is not None and "conn" in o:
        try:
            c = o["conn"]
            fc_self = bool(gint(fld(c, "stop_sent_", "stop_sent")))
            fc_paused = fc_self or gint(c["stop_count"]) > 0 or bool(c["sm"].dereference()["pause"])
            g = o["core"]["group"]
            me_addr = g["nodes"][int(g["my_idx"])]["inc_addr"].string()
            me_name = g["nodes"][int(g["my_idx"])]["name"].string() or me_name
        except Exception as e:
            env.error("flow control: %s" % str(e)[:200])
    cl = al = None
    if r is not None:
        try:
            cl = gint(r["commit_monitor_"]["last_left_"]); al = gint(r["apply_monitor_"]["last_left_"])
        except Exception:
            pass
    for x in rows:
        sid = "session:%d" % x["id"]
        lab = "%s %s" % (x["mode"], x["id"])
        if x["trx_raw"] == "s_certifying" and x["mode_raw"] == "m_local":
            env.node(sid, "session", lab, doing=x["query"] or x["proc"])
            if fc_paused:
                env.node(FC_NODE, "object", "Galera flow control", sub="replication paused cluster-wide")
                env.edge(sid, FC_NODE, "flow control", "replicating its write set while flow control is on")
            else:
                env.node("obj:galera replication", "object", "Galera replication and certification")
                env.edge(sid, "obj:galera replication", "replication", "replicating and certifying its write set")
        s = x["seqno"]
        if not s or r is None:
            continue
        for mon, last, kind, what in (("commit_monitor_", cl, "commit order", "commit"), ("apply_monitor_", al, "replication", "apply")):
            if last is None or s <= last + 1:
                continue
            try:
                st = slot_state(r, mon, s)
            except Exception:
                st = None
            if st != "S_WAITING":
                continue
            want = last + 1
            env.node(sid, "session", lab, doing=x["query"] or x["proc"])
            if want in holders:
                tgt = "session:%d" % holders[want]
                env.node(tgt, "session", "session %d" % holders[want], sub="holds seqno %d" % want)
            else:
                tgt = "obj:galera %s seqno %d" % (what, want)
                env.node(tgt, "object", "%s of seqno %d (no session in this core holds it)" % (what, want))
            env.edge(sid, tgt, kind, "%s order: seqno %d waits for %d" % (what, s, want))
            break
        if fc_self and x["mode_raw"] == "m_high_priority" and me_addr:
            me = "peer:%s" % me_addr
            env.node(me, "peer", me_name, sub="this node: its receive queue pauses the cluster")
            env.node(sid, "session", lab, doing="applying seqno %d" % s)
            env.edge(me, sid, "replication", "the receive queue drains as this applier applies (seqno %d)" % s)


run_reader(RID, main)
