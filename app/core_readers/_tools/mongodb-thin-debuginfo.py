#!/usr/bin/env python3
# mongodb-thin-debuginfo.py — make a mongod debug file usable by gdb.
#
# The distribution's mongod debug file is about 10 GB (7.9 GB of .debug_info, no index): gdb needs more
# than 6 GB of memory and more than 11 minutes to load it and is usually killed first. This writes a THIN
# copy of it: the same ELF, but .debug_info holds only the compile units the DBCanvas MongoDB readers
# need (KEEP below: service context, client, operation context, curop, lock manager, replication,
# RamLog, options, WiredTiger connection/transactions...), packed together, with .debug_aranges emptied.
# The copy is sparse on disk and is found by gdb through the build id.
#
# Usage:
#   mongodb-thin-debuginfo.py list  DEBUGFILE [N]        compile units by size (N largest, default 60), KEEP marked
#   mongodb-thin-debuginfo.py build DEBUGFILE OUTDIR     write OUTDIR/.build-id/xx/yyyy.debug
#   then: gdb -iex "set debug-file-directory OUTDIR" -iex "set index-cache enabled on" ... mongod CORE
# Options: KEEP_RE=<regex on the unit's name> overrides the list of kept units.
#   DEBUGFILE is e.g. /usr/lib/debug/usr/bin/mongod-8.0.40-17.el9.aarch64.debug
#   Cache the result by build id: it is a per-build artefact (about 104 MB of DWARF, built in about 10 s).
# Exit status: 0 done, 1 bad arguments or not an ELF debug file, 2 no unit matched KEEP.
#
# Verified on PSMDB 8.0.40-17 el9 aarch64 (DWARF 5, 64-bit DWARF, GCC 11): 35 of 5,656 units kept,
# gdb then starts in 2.5 s cold / 0.5 s warm at about 1.3 GB. Requires DIE references to stay inside
# their unit (GCC without dwz). Blanking units in place instead crashes gdb: units are packed.
# Python 3 standard library only.
import os, re, struct, sys, time

KEEP = re.compile(r"/(service_context|client|operation_context|curop|lock_manager|locker|resource_catalog|"
                  r"replication_coordinator_impl|topology_coordinator|member_data|repl_set_config|repl_settings|"
                  r"ramlog|server_options|storage_options|mongod_options|wiredtiger_kv_engine|wiredtiger_global_options|"
                  r"client_metadata|asio_session_impl|asio_session|transaction_participant|session_catalog|"
                  r"cursor_manager|clientcursor|background_thread_clock_source|server_parameter|write_concern_options|"
                  r"conn_api|txn|session_api|evict_lru|conn_cache|mongod_main|feature_compatibility_version)\.(cpp|c)$")
if os.environ.get("KEEP_RE"):
    KEEP = re.compile(os.environ["KEEP_RE"])


def usage(msg=None):
    if msg:
        sys.stderr.write("error: %s\n" % msg)
    sys.stderr.write("usage: %s list DEBUGFILE [N] | build DEBUGFILE OUTDIR\n" % os.path.basename(sys.argv[0]))
    sys.exit(1)


def sections(f):
    f.seek(0); eh = f.read(64)
    shoff, = struct.unpack_from("<Q", eh, 0x28); shentsize, shnum, shstrndx = struct.unpack_from("<HHH", eh, 0x3A)
    f.seek(shoff); sh = f.read(shentsize * shnum)
    ent = [struct.unpack_from("<IIQQQQIIQQ", sh, i * shentsize) for i in range(shnum)]
    f.seek(ent[shstrndx][4]); strtab = f.read(ent[shstrndx][5])
    res = {}
    for e in ent:
        name = strtab[e[0]:strtab.index(b"\0", e[0])].decode()
        res[name] = (e[4], e[5], e[2])   # offset, size, flags
    return res

def uleb(b, p):
    r = 0; s = 0
    while True:
        x = b[p]; p += 1; r |= (x & 0x7f) << s; s += 7
        if not x & 0x80: return r, p

FORM_SIZE = {0x01: 8, 0x0b: 1, 0x05: 2, 0x06: 4, 0x07: 8, 0x0e: 4, 0x1f: 4, 0x17: 4, 0x0c: 1, 0x19: 0, 0x25: 1, 0x26: 2, 0x28: 4, 0x29: 1, 0x2a: 2, 0x2c: 4, 0x11: 1, 0x12: 2, 0x13: 4, 0x14: 8, 0x10: 4, 0x20: 8, 0x1e: 16}

def cu_name(f, sec, hdr_end, abbrev_off, osz=4):
    """DW_AT_name of the unit's first DIE (None when it cannot be decoded cheaply)"""
    f.seek(hdr_end); die = f.read(256)
    code, p = uleb(die, 0)
    if code == 0: return ""
    aoff = sec[".debug_abbrev"][0] + abbrev_off
    f.seek(aoff); ab = f.read(1 << 20); q = 0
    while q < len(ab) - 64:
        c, q = uleb(ab, q)
        if c == 0: return None
        tag, q = uleb(ab, q); q += 1
        specs = []
        while True:
            at, q = uleb(ab, q); form, q = uleb(ab, q)
            if form == 0x21: _, q = uleb(ab, q)   # implicit_const (value is sleb; fine for small values)
            if at == 0 and form == 0: break
            specs.append((at, form))
        if c == code: break
    else:
        return None
    for at, form in specs:
        if at == 0x03:
            if form in (0x0e, 0x1f):
                off, = struct.unpack_from("<Q" if osz == 8 else "<I", die, p)
                base = sec[".debug_str" if form == 0x0e else ".debug_line_str"][0]
                f.seek(base + off); s = f.read(512)
                return s[:s.index(b"\0")].decode("utf-8", "replace")
            if form == 0x08: return die[p:die.index(b"\0", p)].decode("utf-8", "replace")
            return None
        if form in (0x0e, 0x1f, 0x17, 0x10, 0x1d): p += osz
        elif form in FORM_SIZE: p += FORM_SIZE[form]
        elif form in (0x0f, 0x0d, 0x1a, 0x15, 0x23, 0x22, 0x1b): _, p = uleb(die, p)
        elif form == 0x08: p = die.index(b"\0", p) + 1
        elif form == 0x21: pass
        else: return None
    return None

def units(f, sec):
    """yield (offset, total length, header length, version, unit type, abbrev offset, offset size) — 32- and 64-bit DWARF"""
    off, size, _ = sec[".debug_info"]; p = off; end = off + size
    while p < end:
        f.seek(p); h = f.read(48)
        ulen, = struct.unpack_from("<I", h, 0)
        if ulen == 0xffffffff:
            ulen, = struct.unpack_from("<Q", h, 4); lh = 12; osz = 8   # 64-bit DWARF (mongod's .debug_info is > 4 GB)
        else:
            lh = 4; osz = 4
        ver, = struct.unpack_from("<H", h, lh)
        fmt = "<Q" if osz == 8 else "<I"
        if ver >= 5:
            utype = h[lh + 2]; aoff, = struct.unpack_from(fmt, h, lh + 4); hl = lh + 4 + osz
            if utype in (2, 6): hl += 8 + osz      # type units: signature + type offset
            elif utype in (4, 5): hl += 8          # skeleton / split compile: dwo id
        else:
            utype = 1; aoff, = struct.unpack_from(fmt, h, lh + 2); hl = lh + 2 + osz + 1
        yield p, lh + ulen, hl, ver, utype, aoff, osz
        p += lh + ulen

def build_id(f, sec):
    noff, nsize, _ = sec[".note.gnu.build-id"]
    f.seek(noff); note = f.read(nsize)
    namesz, descsz, _ = struct.unpack_from("<III", note, 0)
    return note[12 + ((namesz + 3) & ~3):][:descsz].hex()


def write_thin(f, sec, us, keepset, dstf):
    """kept units are packed at the start of .debug_info (unit-relative DIE references stay valid;
    .debug_str/.debug_line/.debug_rnglists/.debug_loclists offsets are untouched); .debug_info shrinks and
    .debug_aranges is emptied so gdb maps addresses from the DIEs themselves"""
    ioff, isize, _ = sec[".debug_info"]
    fsize = os.fstat(f.fileno()).st_size
    with open(dstf, "wb") as o:
        def copy(a, b, to=None):
            f.seek(a); o.seek(a if to is None else to)
            while a < b:
                d = f.read(min(1 << 24, b - a)); o.write(d); a += len(d)
        copy(0, ioff)
        w = ioff
        for u in us:
            if u[0] in keepset:
                copy(u[0], u[0] + u[1], w); w += u[1]
        newsize = w - ioff
        copy(ioff + isize, fsize)
        o.truncate(fsize)
        f.seek(0); eh = f.read(64)
        shoff, = struct.unpack_from("<Q", eh, 0x28); shentsize, shnum, shstrndx = struct.unpack_from("<HHH", eh, 0x3A)
        for i in range(shnum):
            f.seek(shoff + i * shentsize); e = f.read(shentsize)
            off_i, = struct.unpack_from("<Q", e, 24)
            if off_i == ioff and struct.unpack_from("<Q", e, 32)[0] == isize:
                o.seek(shoff + i * shentsize + 32); o.write(struct.pack("<Q", newsize))
            elif ".debug_aranges" in sec and off_i == sec[".debug_aranges"][0] and struct.unpack_from("<Q", e, 32)[0] == sec[".debug_aranges"][1]:
                o.seek(shoff + i * shentsize + 32); o.write(struct.pack("<Q", 0))
    return isize, newsize


def main(argv):
    if len(argv) < 3 or argv[1] not in ("list", "build") or (argv[1] == "build" and len(argv) < 4):
        usage()
    mode, src = argv[1], argv[2]
    if not os.path.isfile(src):
        usage("%s is not a file" % src)
    t0 = time.time()
    with open(src, "rb") as f:
        if f.read(4) != b"\x7fELF":
            usage("%s is not an ELF file" % src)
        sec = sections(f)
        if ".debug_info" not in sec:
            usage("%s has no .debug_info" % src)
        us = list(units(f, sec))
        named = [(u, cu_name(f, sec, u[0] + u[2], u[5], u[6]) if u[4] == 1 else "<unit type %d>" % u[4]) for u in us]
        tot = sum(u[1] for u in us) or 1
        kept = [(u, n) for u, n in named if n and KEEP.search(n)]
        unk = [u for u, n in named if n is None]
        print("units=%d  .debug_info=%.1f MB  unit types=%s  names not decoded=%d  scan %.1fs" % (len(us), tot / 1e6, sorted(set(u[4] for u in us)), len(unk), time.time() - t0))
        print("kept units=%d, %.1f MB of DWARF (%.1f%%)" % (len(kept), sum(u[1] for u, _ in kept) / 1e6, 100.0 * sum(u[1] for u, _ in kept) / tot))
        if mode == "list":
            for u, n in sorted(named, key=lambda x: -x[0][1])[:int(argv[3]) if len(argv) > 3 else 60]:
                print("%10.1f MB  v%d  %s%s" % (u[1] / 1e6, u[3], n, "   KEEP" if n and KEEP.search(n) else ""))
            return 0
        if not kept:
            sys.stderr.write("error: no compile unit matched KEEP\n")
            return 2
        for u, n in kept:
            print("  keep %8.1f MB %s" % (u[1] / 1e6, n))
        bid = build_id(f, sec)
        dst = os.path.join(argv[3], ".build-id", bid[:2]); os.makedirs(dst, exist_ok=True)
        dstf = os.path.join(dst, bid[2:] + ".debug")
        keepset = set(u[0] for u, _ in kept) | set(u[0] for u in unk)   # undecodable units are kept whole
        isize, newsize = write_thin(f, sec, us, keepset, dstf)
        print(".debug_info %.1f MB -> %.1f MB" % (isize / 1e6, newsize / 1e6))
        st = os.stat(dstf)
        print("wrote %s  apparent %.2f GB, on disk %.2f GB, %.1fs" % (dstf, st.st_size / 1e9, st.st_blocks * 512 / 1e9, time.time() - t0))
        print("build id %s" % bid)
        print("use:  gdb -iex 'set debug-file-directory %s' ..." % argv[3])
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
