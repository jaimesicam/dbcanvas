# galera.gcomm: group communication as this node saw it, per peer: the TCP link (gmcast) with last send and
# receive, reconnect attempts, EVS membership (operational, suspected, inactive, last heard), delayed and evict
# lists, PC instances; EVS timers and the view history. Galera time is CLOCK_MONOTONIC: "now" is the newest
# monotonic stamp in the core (the inactivity check refreshes one every 0.5 s).
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' [-ex 'py DBC_TEXT=1'] -x gcomm.py /usr/sbin/mysqld CORE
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

RID = "galera.gcomm"


def period_s(p):
    """gu::datetime::Period -> seconds"""
    for k in ("nsecs", "nsecs_"):
        try: return int(p[k]) / 1e9
        except gdb.error: pass
    return None


def peers(env, o, now):
    pc = o["pc"]; gm = pc["gmcast_"]; evs = pc["evs_"]; pcp = pc["pc_"]
    names = uuid_names(o)
    my = uuid(gm["my_uuid_"])
    P = {}

    def row(u):
        if u not in P:
            nm = names.get(u, {})
            P[u] = {"uuid": u, "peer": nm.get("name", "") or gcomm_short(u), "self": u == my, "flags": []}
        return P[u]

    addr2uuid = {}
    for lst in ("remote_addrs_", "addr_blacklist_"):
        for e in gmap(gm[lst]):
            a = e["second"]; addr = sstr(e["first"]); u = uuid(a["uuid_"])
            addr2uuid[addr] = u
            r = row(u); r["address"] = addr
            if lst == "remote_addrs_":
                rc = int(a["retry_cnt_"])
                r["reconnect"] = ("retry %d, next attempt %s" % (rc, fmt_due(stamp(a["next_reconnect_"]), now))) if rc >= 0 else "-"
                r["connected"] = fmt_ago(stamp(a["last_connect_"]), now)
    for e in gmap(gm["pending_addrs_"]):
        addr = sstr(e["first"])
        r = row(addr2uuid.get(addr, "pending " + addr)); r["address"] = addr; r["flags"].append("pending")
    nlinks = 0
    for e in gmap(gm["proto_map_"].dereference()):
        p = e["second"].dereference(); nlinks += 1
        addr = sstr(p["remote_addr_"]); u = uuid(p["remote_uuid_"])
        if u == NIL_UUID:
            u = addr2uuid.get(addr, "link " + addr)
        r = row(u); r.setdefault("address", addr)
        st = en(p["state_"])
        r["link"] = (r.get("link", "") + "; " if r.get("link") else "") + state_name("gmcast", st)
        r["last_send"], r["last_recv"] = link_times(st, stamp(fld(p, "send_tstamp_", "tstamp_")),
                                                    stamp(fld(p, "recv_tstamp_", "tstamp_")), now)
    for r in P.values():
        if not r["self"] and "link" not in r:
            r["link"] = "no link"
    suspect = inactive = None
    try:
        suspect = period_s(evs["suspect_timeout_"]); inactive = period_s(evs["inactive_timeout_"])
    except gdb.error:
        pass
    for e in gmap(evs["known_"]):
        n = e["second"]; r = row(uuid(e["first"]))
        fl = [k for k in ("operational", "suspected", "inactive") if bool(n[k + "_"])]
        r["evs"] = ",".join(fl) or "-"
        h = stamp(n["tstamp_"]); r["last_heard"] = fmt_ago(h, now)
        ago = secs_ago(h, now)
        if not r["self"] and ago is not None and suspect:
            r["flags"].append("silent %.1f s of suspect %.0f s / inactive %.0f s" % (ago, suspect, inactive or 0))
    for e in rbtree(evs["delayed_list_"]):
        d = e["second"]; r = row(uuid(e["first"]))
        r["flags"].append("DELAYED (%s, %d changes, %s)" % (en(d["state_"]), int(d["state_change_cnt_"]),
                                                             fmt_ago(stamp(d["tstamp_"]), now)))
    for e in gmap(evs["evict_list_"]):
        r = row(uuid(e["first"])); r["flags"].append("EVICTED %s" % fmt_ago(stamp(e["second"]), now))
    for e in gmap(pcp["instances_"]):
        n = e["second"]; r = row(uuid(e["first"]))
        r["pc"] = "%s last_prim %s:%d weight %d seg %d" % ("prim" if bool(n["prim_"]) else "non-prim",
                                                         gcomm_short(uuid(n["last_prim_"]["uuid_"])), int(n["last_prim_"]["seq_"]),
                                                         int(n["weight_"]), int(n["segment_"]))
        if bool(n["evicted_"]): r["flags"].append("evicted (pc)")
    cv = gview(pcp["current_view_"])
    for u, _ in cv["partitioned"]:
        row(u)["flags"].append("partitioned")
    rows = []
    for r in sorted(P.values(), key=lambda r: (not r["self"], r["peer"])):
        r = dict(r); r["flags"] = "; ".join(r["flags"]) + ("this node" if r["self"] and not r["flags"] else "")
        r["uuid"] = gcomm_short(r["uuid"]) if len(r["uuid"]) == 36 else r["uuid"]
        rows.append(r)
    env.section_table("Peers, as this node saw them (%d live link(s))" % nlinks,
                      [("peer", "Peer"), ("address", "Address"), ("uuid", "Uuid"), ("link", "Link"),
                       ("last_send", "Last send"), ("last_recv", "Last receive"), ("evs", "EVS"),
                       ("last_heard", "Last heard"), ("pc", "PC"), ("reconnect", "Reconnect"),
                       ("connected", "Connected (last_seen)"), ("flags", "Flags")], rows)
    env.fact("peers", [{"peer": r["peer"], "self": bool(r.get("self")), "link": r.get("link", ""), "last_heard": r.get("last_heard", ""),
                        "address": r.get("address", ""), "flags": r["flags"]} for r in rows])
    env.field("peer.connected", "read", MISLEADING["last_seen"])
    for r in P.values():
        if not r["self"] and r.get("link") == "no link" and r["uuid"] in [u for u, _ in cv["partitioned"]]:
            env.node("peer:%s" % r.get("address", r["uuid"]), "peer", r["peer"], sub="unreachable from this node")


def evs_part(env, o, now):
    evs = o["pc"]["evs_"]
    items = [kv("EVS state", "%s (%s)" % (state_name("evs", evs["state_"]), en(evs["state_"]))),
             kv("EVS current view", gview_line(gview(evs["current_view_"])))]
    for label, fn in (("install message", lambda: "pending" if int(evs["install_message_"]) else "none"),
                      ("install attempts / timeouts", lambda: "%d / %d" % (int(evs["attempt_seq_"]), int(evs["install_timeout_count_"]))),
                      ("outbound queue bytes", lambda: int(evs["output_"]["outbound_bytes_"])),
                      ("last join sent", lambda: fmt_ago(stamp(evs["last_sent_join_tstamp_"]), now)),
                      ("suspect / inactive / install timeouts", lambda: "%s / %s / %s s" % (
                          period_s(evs["suspect_timeout_"]), period_s(evs["inactive_timeout_"]), period_s(evs["install_timeout_"])))):
        try: items.append(kv(label, fn()))
        except Exception as e: items.append(kv(label, "", "absent", str(e)[:200]))
    env.section_kv("EVS (membership)", items)
    timers = [{"timer": en(e["second"]), "fires": fmt_ago(stamp(e["first"]), now)} for e in gmap(evs["timers_"])]
    if timers:
        env.section_table("EVS timers", [("timer", "Timer"), ("fires", "Fires")], timers)
    hist = []
    for e in rbtree(evs["previous_views_"]):
        t = stamp(e["second"])
        hist.append({"type": en(e["first"]["type_"]), "view": "%s:%d" % (gcomm_short(uuid(e["first"]["uuid_"])), int(e["first"]["seq_"])),
                     "left": fmt_ago(t, now), "_t": t})
    hist.sort(key=lambda h: h["_t"])
    for h in hist: del h["_t"]
    if hist:
        env.section_table("View history (when each view was left, monotonic)", [("type", "Type"), ("view", "View"), ("left", "Left")], hist)


def pc_part(env, o):
    pcp = o["pc"]["pc_"]
    items = [kv("PC state", "%s (%s)" % (state_name("pc", pcp["state_"]), en(pcp["state_"]))),
             kv("pc view (gvwstate)", gview_line(gview(pcp["pc_view_"]))),
             kv("pc current view", gview_line(gview(pcp["current_view_"])))]
    for f in ("weight_", "npvo_", "ignore_sb_", "ignore_quorum_"):
        try: items.append(kv(f.rstrip("_"), str(pcp[f]).lower()))
        except gdb.error: pass
    gc = o["gcomm"]
    for label, fn in (("gcomm uri", lambda: sstr(gc["uri_"]["str_"])), ("GCommConn error", lambda: int(gc["error_"])),
                      ("view delivered to gcs", lambda: gview_line(gview(gc["current_view_"])))):
        try: items.append(kv(label, fn()))
        except Exception as e: items.append(kv(label, "", "absent", str(e)[:200]))
    env.section_kv("PC (primary component)", items)


def main(env):
    o = galera_objs()
    if "pc" not in o:
        env.note(o["why"].get("repl") or o["why"].get("pc") or o["why"].get("ss", ""))
        add_fallback(env)
        return
    now, src = gnow(o)
    env.section_kv("Now on Galera's clock", [
        kv("now (CLOCK_MONOTONIC)", "%d ns" % now if now else "", "inferred" if now else "absent",
           "newest monotonic stamp in the core: %s" % src if now else src)])
    gm = o["pc"]["gmcast_"]
    part(env, "gmcast", lambda: env.section_kv("GMCast", [
        kv("my uuid", uuid(gm["my_uuid_"])), kv("listen", sstr(gm["listen_addr_"])),
        kv("segment", int(gm["segment_"])), kv("isolate", int(gm["isolate_"]))]))
    part(env, "peers", lambda: peers(env, o, now))
    part(env, "evs", lambda: evs_part(env, o, now))
    part(env, "pc", lambda: pc_part(env, o))


run_reader(RID, main)
