# _lib/tls.py: per-thread maps built from the thread pointer (x86-64 fs_base, arm64 NT_ARM_TLS):
# pthread_t ↔ LWP, and "which thread-local slot holds one of these values" (current_thd and the
# like), found by content so no libthread_db and no per-thread gdb evaluation is needed.
# requires: base, elfcore
import re, struct


def best_offset(counts):
    """the key with the highest count (ties: smallest absolute offset), or None"""
    if not counts: return None
    return sorted(counts.items(), key=lambda kv: (-kv[1], abs(kv[0])))[0][0]


def tid_offset_scan(blob, lwp, step=4):
    """offsets in BLOB where the 32-bit LWP is stored"""
    out = []
    for off in range(0, len(blob) - 3, step):
        if struct.unpack_from("<i", blob, off)[0] == lwp: out.append(off)
    return out


def pthread_map(mach=None, thr=None, read=None):
    """({pthread_t: lwp}, K, how). std::thread::id and pthread_t values (InnoDB writer_thread, sync
    cell thread_id, ib mutex m_owner, 'locked by 0x…') are struct pthread addresses; pthread mutexes
    record the owner's LWP. x86-64 (TLS variant II): pthread_t == fs_base. arm64 (variant I):
    struct pthread ends just below tpidr_el0; its tid field is found by content in the 0x900 bytes
    below the thread pointer, pthread_t = tpidr_el0 − K (K = 0x7c0 measured on OL9 glibc 2.34)."""
    read = read or rd
    if mach is None: mach, thr = core_threads()
    if mach == EM_X86_64:
        return dict((t["tls"], l) for l, t in thr.items() if t.get("tls")), 0, "pthread_t = fs_base (x86-64)"
    span = 0x900; cnt = {}
    for l, t in thr.items():
        if not t.get("tls"): continue
        try:
            blob = read(t["tls"] - span, span)
        except Exception:
            continue
        for off in tid_offset_scan(blob, l):
            cnt[off] = cnt.get(off, 0) + 1
    off = best_offset(cnt)
    if off is None: return {}, None, "no struct pthread tid found below the thread pointers"
    TID_IN_PTHREAD = 0xd0   # glibc struct pthread: tid at +0xd0 (aarch64, glibc 2.28–2.39)
    K = span - off + TID_IN_PTHREAD
    return (dict((t["tls"] - K, l) for l, t in thr.items() if t.get("tls")), K,
            "pthread_t = tpidr_el0 - 0x%x (tid found at the same place in %d of %d threads)" % (K, cnt[off], len(thr)))


def tls_slot_scan(mach, thr, values, read=None, sizes=(0x4000, 0x2000, 0x1000, 0x800, 0x400, 0x200)):
    """Find the thread-local slot that holds one of VALUES (a set of ints, e.g. every THD address):
    the same offset from the thread pointer in every thread. Returns ({lwp: value}, offset, count).
    arm64 (variant I): static TLS lies ABOVE tpidr_el0; x86-64 (variant II): BELOW fs_base."""
    read = read or rd
    cnt = {}; hits = {}
    for l, t in thr.items():
        tp = t.get("tls")
        if not tp: continue
        blob = b""
        for size in sizes:
            base = tp if mach == EM_AARCH64 else tp - size
            try:
                blob = read(base, size); break
            except Exception:
                continue
        for off in range(0, len(blob) - 7, 8):
            v = struct.unpack_from("<Q", blob, off)[0]
            if v in values:
                o = off if mach == EM_AARCH64 else off - len(blob)
                cnt[o] = cnt.get(o, 0) + 1; hits.setdefault(o, {})[l] = v
    o = best_offset(cnt)
    if o is None: return {}, None, 0
    return hits[o], o, cnt[o]


def tls_slot_read(mach, thr, offset, read=None):
    """{lwp: 8-byte value at thread pointer + OFFSET} (offset from tls_slot_scan or gdb)"""
    read = read or rd
    out = {}
    for l, t in thr.items():
        if not t.get("tls"): continue
        try:
            out[l] = struct.unpack("<Q", read(t["tls"] + offset, 8))[0]
        except Exception:
            pass
    return out


def tls_offset_from_gdb(var):
    """offset gdb reports for a static TLS variable ('thread-local variable at offset 0x8 …'), or None.
    Note: this is the offset in the module's TLS block, not from the thread pointer (arm64 adds the
    16-byte TCB; x86-64 counts down from fs_base); tls_slot_scan measures the real distance."""
    try:
        s = gdb.execute("info address %s" % var, to_string=True)
    except Exception:
        return None
    m = re.search(r"thread-local variable at offset (0x[0-9a-f]+|\d+)", s)
    return int(m.group(1), 0) if m else None
