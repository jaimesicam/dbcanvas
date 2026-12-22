#!/usr/bin/env python3
# dbcanvas-corewriter.py — write an ELF core of a LIVE process on Linux without gdb, and never
# leave the process stopped.
#
# Why: gdb's `gcore` fails on arm64 hosts whose CPU reports SME without SVE ("Unable to fetch
#   SVE/SSVE vector length"), and on a frozen server it waits for ever on threads in
#   uninterruptible sleep, then leaves the server stopped. This writer stops what it can within a
#   short limit, takes the registers of the threads that will not stop from
#   /proc/PID/task/TID/syscall (synthesized, and reported), copies memory from /proc/PID/mem, and
#   always lets the process go on: try/finally, signal handlers and a watchdog process that kills
#   the writer (the kernel then detaches it) and sends SIGCONT if the writer itself gets stuck.
#
# Usage (root; python3, standard library only; aarch64 and x86_64):
#   dbcanvas-corewriter.py PID OUT [--stop-limit 2] [--timeout 600] [--filter 0x33]
#                                  [--no-cont-if-stopped] [--estimate] [--force]
#   OUT is a file, or a directory (the core is then OUT/core.<comm>.<pid>.<epoch>).
#   --estimate  stops nothing: prints the size the core would have, from smaps.
#   The last line printed is a JSON summary: threads, stopped, synthesized, bytes, took.
#
# What goes in (like the kernel's own core): coredump_filter decides (default the process's own
#   /proc/PID/coredump_filter): bit0 anonymous private, bit1 anonymous shared, bit2 file private,
#   bit3 file shared, bit4 ELF header page, bit5/6 hugetlb private/shared. Regions flagged dd
#   (MADV_DONTDUMP: InnoDB's buffer pool) or io are left out. File-backed private mappings that
#   were written (relocations, .data) and read-only private file mappings (r--p: RELRO, .dynamic,
#   the ELF headers) are dumped whole, or gdb finds no shared libraries. Anonymous private memory
#   is read page by page as /proc/PID/pagemap says it exists (present or swapped), so the file is
#   sparse. Notes: NT_PRSTATUS, NT_FPREGSET, NT_SIGINFO per thread (+ NT_ARM_TLS, NT_ARM_PAC_MASK
#   on aarch64, NT_X86_XSTATE on x86_64), NT_PRPSINFO, NT_AUXV, NT_FILE, and a "DBCANVAS" note
#   with this summary (which threads were synthesized, the wall clock at the stop).
#
# Ported and merged from the core-dump labs: mysql-hang/00-nostopcore.py (seize with a limit,
#   synthesized registers), mongodb/00-livecore.py (smaps + pagemap, NT_FILE/NT_AUXV/NT_PRPSINFO),
#   valkey/00-take-core-nostop.py (r--p file mappings whole).
import ctypes
import errno
import json
import os
import platform
import select
import signal
import struct
import sys
import time

PTRACE_DETACH, PTRACE_GETREGSET = 17, 0x4204
PTRACE_SEIZE, PTRACE_INTERRUPT = 0x4206, 0x4207
NT_PRSTATUS, NT_FPREGSET, NT_PRPSINFO, NT_AUXV = 1, 2, 3, 6
NT_SIGINFO, NT_FILE = 0x53494749, 0x46494C45
NT_X86_XSTATE, NT_ARM_TLS, NT_ARM_PAC_MASK = 0x202, 0x401, 0x406
NT_DBCANVAS = 0x44424301
WALL = 0x40000000
PN_XNUM = 0xFFFF

ARCHES = {
    # machine: (e_machine, gp regs bytes, fp regs bytes)
    "x86_64": (62, 27 * 8, 512),
    "aarch64": (183, 34 * 8, 528),
}


class Abort(Exception):
    pass


class IOV(ctypes.Structure):
    _fields_ = [("base", ctypes.c_void_p), ("len", ctypes.c_size_t)]


_libc = None


def libc():
    global _libc
    if _libc is None:
        _libc = ctypes.CDLL(None, use_errno=True)
        _libc.ptrace.restype = ctypes.c_long
        _libc.ptrace.argtypes = [ctypes.c_long, ctypes.c_long, ctypes.c_void_p, ctypes.c_void_p]
    return _libc


def ptrace(req, tid, addr=0, data=0):
    r = libc().ptrace(req, tid, addr, data)
    if r < 0:
        e = ctypes.get_errno()
        raise OSError(e, os.strerror(e))
    return r


def regset(tid, nt, size):
    buf = ctypes.create_string_buffer(size)
    iov = IOV(ctypes.cast(buf, ctypes.c_void_p), size)
    try:
        ptrace(PTRACE_GETREGSET, tid, nt, ctypes.addressof(iov))
    except OSError:
        return None
    return buf.raw[:iov.len]


def note(name, typ, desc):
    n = name + b"\0"
    return struct.pack("<III", len(n), len(desc), typ) + n + b"\0" * (-len(n) % 4) + desc + b"\0" * (-len(desc) % 4)


def read(path, mode="r"):
    with open(path, mode) as f:
        return f.read()


# ---- pure functions (unit-tested) ----

def parse_smaps(text):
    """Mappings of /proc/PID/smaps: start, end, perms, off, inode, path, and the counters used."""
    maps, cur = [], None
    for line in text.splitlines():
        p = line.split()
        if not p:
            continue
        if "-" in p[0] and not p[0].endswith(":") and len(p) >= 5:
            a, b = [int(x, 16) for x in p[0].split("-")]
            cur = dict(start=a, end=b, perms=p[1], off=int(p[2], 16), inode=int(p[4]),
                       path=" ".join(p[5:]), anon=0, rss=0, swap=0, flags=[])
            maps.append(cur)
        elif cur is not None and p[0] == "Anonymous:":
            cur["anon"] = int(p[1]) * 1024
        elif cur is not None and p[0] == "Rss:":
            cur["rss"] = int(p[1]) * 1024
        elif cur is not None and p[0] == "Swap:":
            cur["swap"] = int(p[1]) * 1024
        elif cur is not None and p[0] == "VmFlags:":
            cur["flags"] = p[1:]
    return maps


def is_file_backed(m):
    return m["path"].startswith("/") and m["inode"] != 0


def is_anon_shared(m):
    # a shared mapping whose file has no name left: MAP_SHARED|MAP_ANONYMOUS (/dev/zero (deleted)),
    # SysV shared memory (/SYSV…), memfd: the kernel counts these as anonymous shared.
    p = m["path"]
    return p == "" or p.endswith("(deleted)") or p.startswith("/SYSV") or p.startswith("/memfd:") or m["inode"] == 0


def choose(m, filt, page=4096):
    """(how, bytes, reason): how is 'pages' (anonymous, pagemap), 'whole', 'header' or 'skip'."""
    size = m["end"] - m["start"]
    perms, fl, path = m["perms"], m["flags"], m["path"]
    shared = perms[3:4] == "s" or "sh" in fl
    if path == "[vsyscall]" or path.startswith("[vvar"):
        return "skip", 0, "special"
    if path == "[vdso]":
        return "whole", size, "vdso"
    if "dd" in fl:
        return "skip", 0, "dontdump"
    if "io" in fl or "pf" in fl:
        return "skip", 0, "io"
    if "r" not in perms:
        return "skip", 0, "unreadable"
    if "ht" in fl:
        bit = 6 if shared else 5
        return ("whole", size, "hugetlb") if filt & (1 << bit) else ("skip", 0, "filter")
    if shared:
        bit = 1 if is_anon_shared(m) else 3
        return ("whole", size, "shared") if filt & (1 << bit) else ("skip", 0, "filter")
    if not is_file_backed(m):
        return ("pages", size, "anon") if filt & 1 else ("skip", 0, "filter")
    # private file mapping
    if m["anon"] > 0 and filt & 1:
        return "whole", size, "file-written"
    if filt & 4:
        return "whole", size, "file-private"
    if "w" not in perms and "x" not in perms:
        return "whole", size, "file-readonly"   # r--p: RELRO, .dynamic, ELF headers (valkey lab)
    if m["off"] == 0 and filt & 16:
        return "header", min(size, page), "elf-header"
    return "skip", 0, "filter"


def keep_header(m, why):
    """A mapping left out still gets a program header (with no bytes) when it is a file
    mapping the filter excluded: gdb then reads it from the file, as from a kernel core.
    Memory that is not in the core for any other reason (MADV_DONTDUMP, guard pages,
    excluded anonymous memory) gets none, so reading it is an error, not zeros."""
    return why == "filter" and is_file_backed(m)


def estimate_bytes(m, how, size):
    """What a mapping will put in the file (the sparse file's real size, not its length)."""
    if how == "pages":
        return min(size, m["rss"] + m["swap"])
    return size


def synth_regs(arch, fields, gp_size):
    """Registers of a thread that did not stop, from /proc/PID/task/TID/syscall.
    'NR a1 .. a6 SP PC' (in a system call), '-1 SP PC' (blocked, not in one), 'running'."""
    n = gp_size // 8
    r = [0] * n
    if len(fields) not in (3, 9):
        return None, "no registers (%s)" % (" ".join(fields) or "unreadable")
    sp, pc = int(fields[-2], 16), int(fields[-1], 16)
    args = [int(x, 16) for x in fields[1:7]] if len(fields) == 9 else []
    nr = int(fields[0]) & (2 ** 64 - 1)
    if arch == "aarch64":
        for i, a in enumerate(args):
            r[i] = a
        if args:
            r[8] = nr
        r[31], r[32] = sp, pc
        kind = "pc, sp, x0-x5, x8" if args else "pc, sp"
    else:
        # user_regs_struct: r15 r14 r13 r12 rbp rbx r11 r10 r9 r8 rax rcx rdx rsi rdi orig_rax
        #                   rip cs eflags rsp ss fs_base gs_base ds es fs gs
        if args:
            r[14], r[13], r[12], r[7], r[9], r[8] = args   # rdi rsi rdx r10 r8 r9
            r[15] = nr                                      # orig_rax
            r[10] = (-errno.EINTR) & (2 ** 64 - 1)
        else:
            r[15] = 2 ** 64 - 1
        r[16], r[19] = pc, sp
        r[17], r[18], r[20] = 0x33, 0x246, 0x2B
        kind = "rip, rsp, rdi, rsi, rdx, r10, r8, r9, orig_rax" if args else "rip, rsp"
    return r, kind


def map_end(maps, addr):
    for m in maps:
        if m["start"] <= addr < m["end"]:
            return m["end"]
    return None


def parse_filter(s):
    return int(s, 16) if s else 0x33


# ---- the core ----

class Writer:
    def __init__(self, pid, out, stop_limit=2.0, filt=None, cont=True, cont_if_stopped=True):
        self.pid, self.out = pid, out
        self.stop_limit = stop_limit
        self.cont, self.cont_if_stopped = cont, cont_if_stopped
        self.arch = platform.machine()
        if self.arch not in ARCHES:
            raise Abort("architecture %s is not supported (aarch64, x86_64)" % self.arch)
        self.machine, self.gp_size, self.fp_size = ARCHES[self.arch]
        self.page = os.sysconf("SC_PAGE_SIZE")
        self.filt_given = filt
        self.seized, self.stopped = [], set()
        self.summary = {"pid": pid, "arch": self.arch, "notes": []}
        self.created = None
        self.state_before = None

    def proc(self, *p):
        return "/proc/%d/" % self.pid + "/".join(str(x) for x in p)

    def state(self):
        st = read(self.proc("stat"))
        self.state_before = st[st.rindex(")") + 2:].split()[0]
        return self.state_before

    def filter(self):
        if self.filt_given is not None:
            return self.filt_given
        try:
            return int(read(self.proc("coredump_filter")).strip(), 16)
        except (OSError, ValueError):
            return 0x33

    def plan(self):
        maps = parse_smaps(read(self.proc("smaps")))
        filt = self.filter()
        self.filt_used = filt
        out, excluded, est = [], {}, 0
        for m in maps:
            how, n, why = choose(m, filt, self.page)
            if how == "skip":
                excluded[why] = excluded.get(why, 0) + (m["end"] - m["start"])
            else:
                est += estimate_bytes(m, how, n)
            if how != "skip" or keep_header(m, why):
                out.append((m, how, n))
        return maps, out, excluded, filt, est

    # -- stopping --
    def seize_all(self):
        seen = set()
        while True:
            try:
                tids = sorted(int(t) for t in os.listdir(self.proc("task")))
            except OSError:
                raise Abort("process %d is gone" % self.pid)
            new = [t for t in tids if t not in seen]
            if not new:
                break
            for t in new:
                seen.add(t)
                try:
                    ptrace(PTRACE_SEIZE, t)
                    self.seized.append(t)
                    ptrace(PTRACE_INTERRUPT, t)
                except OSError as e:
                    if e.errno != errno.ESRCH:
                        self.summary["notes"].append("thread %d: seize failed: %s" % (t, e.strerror))
        if not self.seized:
            raise Abort("ptrace refused (run as root; a container needs SYS_PTRACE)")
        deadline = time.time() + self.stop_limit
        live = set(self.seized)
        while len(self.stopped) < len(live) and time.time() < deadline:
            progressed = False
            for t in list(live):
                if t in self.stopped:
                    continue
                try:
                    r, st = os.waitpid(t, WALL | os.WNOHANG)
                except ChildProcessError:
                    live.discard(t)
                    continue
                if r == t:
                    if os.WIFSTOPPED(st):
                        self.stopped.add(t)
                    else:
                        live.discard(t)   # exited meanwhile
                    progressed = True
            if not progressed:
                time.sleep(0.005)
        self.threads = sorted(live, key=lambda t: (t != self.pid, t))

    def release(self):
        for t in self.seized:
            try:
                ptrace(PTRACE_DETACH, t)
            except OSError:
                pass   # still in the kernel: detached when this process exits
        self.seized = []

    # -- notes --
    def task_info(self, t):
        try:
            st = read(self.proc("task", t, "stat"))
            f = st[st.rindex(")") + 2:].split()
            hz = os.sysconf("SC_CLK_TCK")
            ut, stt = int(f[11]), int(f[12])
            stat = {"state": f[0], "ppid": int(f[1]), "pgrp": int(f[2]), "sid": int(f[3]),
                    "utime": (ut // hz, (ut % hz) * 1000000 // hz), "stime": (stt // hz, (stt % hz) * 1000000 // hz)}
        except (OSError, ValueError, IndexError):
            stat = {"state": "?", "ppid": 0, "pgrp": 0, "sid": 0, "utime": (0, 0), "stime": (0, 0)}
        pend = blk = 0
        try:
            for ln in read(self.proc("task", t, "status")).splitlines():
                if ln.startswith("SigPnd:"):
                    pend = int(ln.split()[1], 16)
                elif ln.startswith("SigBlk:"):
                    blk = int(ln.split()[1], 16)
        except (OSError, ValueError):
            pass
        stat["pend"], stat["blk"] = pend, blk
        return stat

    def prstatus(self, t, gp, info):
        head = struct.pack("<iiih2xQQiiii", 0, 0, 0, 0, info["pend"], info["blk"], t, info["ppid"], info["pgrp"], info["sid"])
        tv = struct.pack("<qqqq", info["utime"][0], info["utime"][1], info["stime"][0], info["stime"][1]) + bytes(32)
        return head + tv + gp.ljust(self.gp_size, b"\0")[:self.gp_size] + struct.pack("<i4x", 1)

    def build_notes(self, maps):
        notes = []
        info0 = self.task_info(self.pid)
        st = read(self.proc("stat"))
        comm = st[st.index("(") + 1:st.rindex(")")]
        self.summary["comm"] = comm
        try:
            uid, gid = os.stat(self.proc()).st_uid, os.stat(self.proc()).st_gid
            args = read(self.proc("cmdline"), "rb").replace(b"\0", b" ").strip()[:79]
        except OSError:
            uid = gid = 0
            args = b""
        nice = 0
        try:
            nice = int(st[st.rindex(")") + 2:].split()[16])
        except (ValueError, IndexError):
            pass
        sname = (self.state_before or "R")[0]
        notes.append(note(b"CORE", NT_PRPSINFO, struct.pack(
            "<bbbb4xQIIiiii16s80s", "RSDTZW".find(sname) if sname in "RSDTZW" else 0, ord(sname), 0, nice, 0,
            uid, gid, self.pid, info0["ppid"], info0["pgrp"], info0["sid"], comm.encode()[:15], args)))
        # registers
        stopped_regs, tps = {}, {}
        for t in self.threads:
            if t in self.stopped:
                gp = regset(t, NT_PRSTATUS, self.gp_size)
                if gp is None:
                    continue
                stopped_regs[t] = gp
                if self.arch == "aarch64":
                    x = regset(t, NT_ARM_TLS, 16)
                    tps[t] = struct.unpack_from("<Q", x)[0] if x else 0
                else:
                    tps[t] = struct.unpack_from("<Q", gp, 21 * 8)[0]
        # the thread pointer of a thread that did not stop: its stack mapping's end minus the
        # distance the stopped threads show (glibc puts struct pthread at the top of the stack)
        deltas = {}
        for t, gp in stopped_regs.items():
            sp = struct.unpack_from("<Q", gp, (31 if self.arch == "aarch64" else 19) * 8)[0]
            me = map_end(maps, sp)
            if me and tps.get(t) and t != self.pid:
                deltas[me - tps[t]] = deltas.get(me - tps[t], 0) + 1
        tpdelta = max(deltas, key=deltas.get) if deltas else None
        synthesized, missing = [], []
        for t in self.threads:
            info = info0 if t == self.pid else self.task_info(t)
            if t in stopped_regs:
                gp = stopped_regs[t]
                fp = regset(t, NT_FPREGSET, self.fp_size)
            else:
                try:
                    fields = read(self.proc("task", t, "syscall")).split()
                except OSError:
                    fields = []
                regs, kind = synth_regs(self.arch, fields, self.gp_size)
                if regs is None:
                    missing.append({"tid": t, "state": info["state"], "why": kind})
                    regs = [0] * (self.gp_size // 8)
                me = map_end(maps, regs[31] if self.arch == "aarch64" else regs[19])
                tp = (me - tpdelta) if (me and tpdelta) else 0
                if self.arch == "x86_64":
                    regs[21] = tp
                tps[t] = tp
                gp = struct.pack("<%dQ" % len(regs), *regs)
                fp = None
                if fields and len(fields) in (3, 9):
                    synthesized.append({"tid": t, "state": info["state"], "syscall": " ".join(fields),
                                        "regs": kind, "tp_guess": "0x%x" % tp if tp else None})
            notes.append(note(b"CORE", NT_PRSTATUS, self.prstatus(t, gp, info)))
            notes.append(note(b"CORE", NT_FPREGSET, (fp or b"").ljust(self.fp_size, b"\0")))
            # the stop was ours, not a signal the process got: the note is there (gdb's $_siginfo,
            # readers looking for it) and says no signal (si_signo 0)
            notes.append(note(b"CORE", NT_SIGINFO, bytes(128)))
            if self.arch == "aarch64":
                notes.append(note(b"LINUX", NT_ARM_TLS, struct.pack("<Q", tps.get(t, 0))))
                if t in stopped_regs:
                    pac = regset(t, NT_ARM_PAC_MASK, 16)
                    if pac:
                        notes.append(note(b"LINUX", NT_ARM_PAC_MASK, pac))
            elif t in stopped_regs:
                xs = regset(t, NT_X86_XSTATE, 16384)
                if xs:
                    notes.append(note(b"LINUX", NT_X86_XSTATE, xs))
        try:
            notes.append(note(b"CORE", NT_AUXV, read(self.proc("auxv"), "rb")))
        except OSError:
            pass
        fent = [(m["start"], m["end"], m["off"] // self.page, m["path"]) for m in maps if m["path"].startswith("/")]
        notes.append(note(b"CORE", NT_FILE, struct.pack("<QQ", len(fent), self.page)
                          + b"".join(struct.pack("<QQQ", a, b, o) for a, b, o, _ in fent)
                          + b"".join(p.encode() + b"\0" for _, _, _, p in fent)))
        self.summary["synthesized"] = synthesized
        self.summary["no_registers"] = missing
        return notes

    # -- memory --
    def write_core(self, out, plan, notes, at):
        segs = [(m, how, n) for m, how, n in plan]
        # the DBCANVAS note goes last, with what is known before memory is copied
        meta = {"writer": "dbcanvas-corewriter", "v": 1, "pid": self.pid, "at": at,
                "threads": len(self.threads), "stopped": len(self.stopped & set(self.threads)),
                "synthesized": [s["tid"] for s in self.summary["synthesized"]]}
        if getattr(self, "filt_used", None) is not None:
            meta["coredump_filter"] = "%08x" % self.filt_used
        nb = b"".join(notes) + note(b"DBCANVAS", NT_DBCANVAS, json.dumps(meta, sort_keys=True).encode())
        phnum = len(segs) + 1
        xnum = phnum >= PN_XNUM
        hdr = 64 + 56 * phnum
        shoff = 0
        if xnum:
            shoff = hdr
            hdr += 64
        off = hdr + len(nb)
        off += -off % self.page
        written = holes = 0
        zero = bytes(1 << 20)
        fd = os.open(out, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        self.created = out
        with os.fdopen(fd, "wb") as o, open(self.proc("mem"), "rb", 0) as mem, open(self.proc("pagemap"), "rb", 0) as pm:
            eh = struct.pack("<16sHHIQQQIHHHHHH", b"\x7fELF\x02\x01\x01" + bytes(9), 4, self.machine, 1, 0, 64, shoff, 0,
                             64, 56, PN_XNUM if xnum else phnum, 64 if xnum else 0, 1 if xnum else 0, 0)
            ph = [struct.pack("<IIQQQQQQ", 4, 0, hdr, 0, 0, len(nb), 0, 4)]
            lay = []
            for m, how, n in segs:
                pf = (4 if "r" in m["perms"] else 0) | (2 if "w" in m["perms"] else 0) | (1 if "x" in m["perms"] else 0)
                size = m["end"] - m["start"]
                ph.append(struct.pack("<IIQQQQQQ", 1, pf, off, m["start"], 0, n, size, self.page))
                lay.append((m, how, n, off))
                off += n
            o.write(eh)
            o.write(b"".join(ph))
            if xnum:
                o.write(struct.pack("<IIQQQQIIQQ", 0, 0, 0, 0, 0, 0, 0, phnum, 0, 0))
            o.write(nb)
            for m, how, n, foff in lay:
                if not n:
                    continue
                start = m["start"]
                if how == "pages":
                    runs = self.present_runs(pm, start, n)
                else:
                    runs = [(0, n)]
                for a, ln in runs:
                    pos = 0
                    while pos < ln:
                        k = min(1 << 20, ln - pos)
                        try:
                            b = os.pread(mem.fileno(), k, start + a + pos)
                        except OSError:
                            b = b""
                        if b and b != zero[:len(b)]:
                            o.seek(foff + a + pos)
                            o.write(b)
                            written += len(b)
                        else:
                            holes += k
                        pos += k
            o.truncate(off)
        return off, written

    def present_runs(self, pm, start, n):
        npg = n // self.page
        runs, i = [], 0
        while i < npg:
            k = min(npg - i, 65536)
            try:
                ent = os.pread(pm.fileno(), k * 8, (start // self.page + i) * 8)
            except OSError:
                return [(0, n)]
            vals = struct.unpack("<%dQ" % (len(ent) // 8), ent)
            j = 0
            while j < len(vals):
                if vals[j] >> 62 == 0:   # bit 63 present, bit 62 swapped
                    j += 1
                    continue
                s = j
                while j < len(vals) and vals[j] >> 62:
                    j += 1
                a = (i + s) * self.page
                if runs and runs[-1][0] + runs[-1][1] == a:
                    runs[-1] = (runs[-1][0], runs[-1][1] + (j - s) * self.page)
                else:
                    runs.append((a, (j - s) * self.page))
            if not vals:
                break
            i += len(vals)
        return runs


def out_path(out, pid):
    if os.path.isdir(out):
        try:
            st = read("/proc/%d/stat" % pid)
            comm = st[st.index("(") + 1:st.rindex(")")]
        except OSError:
            comm = "proc"
        comm = "".join(c if c.isalnum() or c in "-_." else "_" for c in comm) or "proc"
        return os.path.join(out, "core.%s.%d.%d" % (comm, pid, int(time.time())))
    return out


def watchdog(pid, timeout, cont, core):
    """A child that outlives a stuck writer: if the writer is not done within timeout it is
    killed (the kernel then detaches its tracees), the partial core is removed, the target gets
    SIGCONT, and the JSON summary line is printed here instead."""
    r, w = os.pipe()
    child = os.fork()
    if child:
        os.close(r)
        return w, child
    os.close(w)
    writer = os.getppid()
    try:
        os.setsid()
    except OSError:
        pass
    ready, _, _ = select.select([r], [], [], timeout)
    msg = os.read(r, 16) if ready else b""
    if not ready:
        sys.stdout.write(json.dumps({"ok": False, "pid": pid, "core": core, "sigcont": cont, "error":
                                     "the writer did not finish within %ss: it was killed, the process let go and the partial core removed" % timeout},
                                    sort_keys=True) + "\n")
        sys.stdout.flush()
        try:
            os.kill(writer, signal.SIGKILL)
        except OSError:
            pass
        time.sleep(0.5)
        try:
            os.unlink(core)
        except OSError:
            pass
    if cont and msg != b"nocont":
        try:
            os.kill(pid, signal.SIGCONT)
        except OSError:
            pass
    os._exit(0)


def main(argv):
    args, opts = [], {"stop-limit": "2", "timeout": "600", "filter": None}
    flags = set()
    i = 0
    while i < len(argv):
        a = argv[i]
        if a in ("--stop-limit", "--timeout", "--filter"):
            opts[a[2:]] = argv[i + 1]
            i += 2
            continue
        if a in ("--no-cont-if-stopped", "--estimate", "--force", "--no-cont", "--keep-partial"):
            flags.add(a[2:])
        elif a in ("-h", "--help"):
            print(__doc__ or open(__file__).read().split("\nimport ")[0])
            return 0
        else:
            args.append(a)
        i += 1
    if len(args) < (1 if "estimate" in flags else 2):
        sys.stderr.write("usage: dbcanvas-corewriter.py PID OUT [--stop-limit S] [--timeout S] [--filter HEX] "
                         "[--no-cont-if-stopped] [--estimate] [--force]\n")
        return 2
    t0 = time.time()
    pid = int(args[0])
    summary = {"ok": False, "pid": pid}
    try:
        w = Writer(pid, None, float(opts["stop-limit"]), parse_filter(opts["filter"]) if opts["filter"] else None)
        summary = w.summary
        summary["ok"] = False
        maps, plan, excluded, filt, est = w.plan()
        summary.update({"coredump_filter": "%08x" % filt, "mappings": len(maps), "estimate_bytes": est,
                        "apparent_bytes": sum(n for _, _, n in plan),
                        "excluded": {k: v for k, v in excluded.items()}})
        if "estimate" in flags:
            summary["ok"] = True
            summary["estimate_pause_s"] = round(est / (800 << 20), 2)
            summary["threads"] = len(os.listdir("/proc/%d/task" % pid))
            print(json.dumps(summary, sort_keys=True))
            return 0
        out = out_path(args[1], pid)
        summary["core"] = out
        d = os.path.dirname(os.path.abspath(out))
        sv = os.statvfs(d)
        free = sv.f_bavail * sv.f_frsize
        if free < est + (256 << 20) and "force" not in flags:
            raise Abort("not enough space in %s: the core needs about %d MiB, %d MiB is free" % (d, est >> 20, free >> 20))
        was = w.state()
        summary["was_stopped_before"] = was in ("T", "t")
        cont = "no-cont" not in flags and not ("no-cont-if-stopped" in flags and summary["was_stopped_before"])
        sys.stdout.flush()
        wd_fd, wd_pid = watchdog(pid, float(opts["timeout"]), cont, out)
        handled = {}

        def on_signal(signo, _frame):
            raise Abort("interrupted by signal %d" % signo)
        for s in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP, signal.SIGQUIT, signal.SIGPIPE):
            handled[s] = signal.signal(s, on_signal)
        paused = 0.0
        ts = time.time()
        try:
            w.seize_all()
            t_stop = time.time()
            summary["stop_s"] = round(t_stop - ts, 3)
            # the memory map again, now that the process is stopped
            maps, plan, excluded, filt, est = w.plan()
            notes = w.build_notes(maps)
            apparent, written = w.write_core(out, plan, notes, round(t_stop, 3))
            summary.update({"apparent_bytes": apparent, "bytes": written, "mappings": len(maps),
                            "excluded": excluded, "at": round(t_stop, 3)})
        finally:
            w.release()
            paused = time.time() - ts
            if cont:
                try:
                    os.kill(pid, signal.SIGCONT)
                except OSError:
                    pass
            try:
                os.write(wd_fd, b"done" if cont else b"nocont")
                os.close(wd_fd)
            except OSError:
                pass
            for s, h in handled.items():
                signal.signal(s, h)
        summary.update({"ok": True, "threads": len(w.threads), "stopped": len(w.stopped & set(w.threads)),
                        "paused_s": round(paused, 3), "sigcont": cont})
        if summary["synthesized"]:
            summary["notes"].append("%d thread(s) did not stop within %ss: registers synthesized from /proc/PID/task/TID/syscall"
                                    % (len(summary["synthesized"]), opts["stop-limit"]))
        try:
            os.waitpid(wd_pid, 0)
        except ChildProcessError:
            pass
    except Abort as e:
        summary["error"] = str(e)
    except OSError as e:
        summary["error"] = "%s: %s" % (getattr(e, "filename", "") or "", e.strerror or e)
    created = getattr(locals().get("w"), "created", None)
    if not summary.get("ok") and created and "keep-partial" not in flags:
        try:
            os.unlink(created)
        except OSError:
            pass
    summary["took_s"] = round(time.time() - t0, 3)
    print(json.dumps(summary, sort_keys=True))
    return 0 if summary.get("ok") else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
