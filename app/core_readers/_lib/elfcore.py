# _lib/elfcore.py: the core file's own notes, read straight from the file (needs: none):
# threads with their registers and thread pointer (x86-64 fs_base, arm64 NT_ARM_TLS),
# NT_PRPSINFO, NT_SIGINFO, NT_AUXV, NT_FILE, and the PT_LOAD table.
# requires: base
import json, struct

EM_X86_64 = 62
EM_AARCH64 = 183
NT_PRSTATUS = 1
NT_PRPSINFO = 3
NT_AUXV = 6
NT_SIGINFO = 0x53494749
NT_FILE = 0x46494c45
NT_ARM_TLS = 0x401
NT_DBCANVAS = 0x44424301   # DBCanvas core writer: JSON {writer, v, pid, at (epoch s of the stop), threads, stopped, synthesized [tid]}
PN_XNUM = 0xffff
PT_LOAD = 1
PT_NOTE = 4

ARCH_NAME = {EM_X86_64: "x86-64", EM_AARCH64: "aarch64"}

# user_regs_struct order (x86-64)
X64_REGS = ("r15 r14 r13 r12 rbp rbx r11 r10 r9 r8 rax rcx rdx rsi rdi orig_rax rip cs eflags rsp ss "
            "fs_base gs_base ds es fs gs").split()


def iter_notes(blob):
    """(name bytes, type, desc bytes) of each ELF note in BLOB"""
    p = 0; n = len(blob)
    while p + 12 <= n:
        nn, dn, ty = struct.unpack_from("<III", blob, p); p += 12
        name = blob[p:p + nn].rstrip(b"\0"); p += (nn + 3) & ~3
        desc = blob[p:p + dn]; p += (dn + 3) & ~3
        yield name, ty, desc


def decode_prstatus(mach, desc):
    """one thread from an NT_PRSTATUS desc: lwp, cursig, pc, sp, syscall nr, args[6], regs, tls"""
    lwp = struct.unpack_from("<i", desc, 32)[0]
    sig = struct.unpack_from("<H", desc, 12)[0]
    ppid = struct.unpack_from("<i", desc, 36)[0]
    if mach == EM_AARCH64:
        r = struct.unpack_from("<34Q", desc, 112)
        regs = dict(("x%d" % i, r[i]) for i in range(31)); regs.update(sp=r[31], pc=r[32], pstate=r[33])
        # a thread synthesized from /proc/PID/task/TID/syscall by a no-stop core writer has only
        # x0..x8 (call and arguments), sp and pc
        synth = not any(r[9:31]) and not r[33]
        return dict(lwp=lwp, sig=sig, ppid=ppid, pc=r[32], sp=r[31], nr=r[8], args=list(r[0:6]), tls=0,
                    synth=synth, regs=regs)
    if mach == EM_X86_64:
        r = struct.unpack_from("<27Q", desc, 112)
        regs = dict(zip(X64_REGS, r))
        return dict(lwp=lwp, sig=sig, ppid=ppid, pc=r[16], sp=r[19], nr=r[15],
                    args=[r[14], r[13], r[12], r[7], r[9], r[8]], tls=r[21], synth=False, regs=regs)
    return dict(lwp=lwp, sig=sig, ppid=ppid, pc=0, sp=0, nr=None, args=[], tls=0, synth=False, regs={})


def decode_prpsinfo(desc):
    """struct elf_prpsinfo (64-bit Linux): state, uid, gid, pid, ppid, fname, psargs (80 bytes, truncated)"""
    if len(desc) < 136: return {}
    st, sname, zomb, nice = struct.unpack_from("<bcbb", desc, 0)
    flag, = struct.unpack_from("<Q", desc, 8)
    uid, gid, pid, ppid, pgrp, sid = struct.unpack_from("<IIiiii", desc, 16)
    fname = desc[40:56].split(b"\0", 1)[0].decode("utf-8", "replace")
    psargs = desc[56:136].split(b"\0", 1)[0].decode("utf-8", "replace").rstrip()
    return dict(state=sname.decode("ascii", "replace"), uid=uid, gid=gid, pid=pid, ppid=ppid, pgrp=pgrp,
                sid=sid, fname=fname, psargs=psargs, flag=flag)


SI_CODES = {0: "SI_USER", 0x80: "SI_KERNEL", -1: "SI_QUEUE", -2: "SI_TIMER", -3: "SI_MESGQ", -4: "SI_ASYNCIO",
            -5: "SI_SIGIO", -6: "SI_TKILL", -7: "SI_DETHREAD", -60: "SI_ASYNCNL"}
SEGV_CODES = {1: "SEGV_MAPERR", 2: "SEGV_ACCERR", 3: "SEGV_BNDERR", 4: "SEGV_PKUERR", 5: "SEGV_ACCADI",
              6: "SEGV_ADIDERR", 7: "SEGV_ADIPERR", 8: "SEGV_MTEAERR", 9: "SEGV_MTESERR"}
BUS_CODES = {1: "BUS_ADRALN", 2: "BUS_ADRERR", 3: "BUS_OBJERR", 4: "BUS_MCEERR_AR", 5: "BUS_MCEERR_AO"}
FPE_CODES = {1: "FPE_INTDIV", 2: "FPE_INTOVF", 3: "FPE_FLTDIV", 4: "FPE_FLTOVF", 5: "FPE_FLTUND",
             6: "FPE_FLTRES", 7: "FPE_FLTINV", 8: "FPE_FLTSUB"}
ILL_CODES = {1: "ILL_ILLOPC", 2: "ILL_ILLOPN", 3: "ILL_ILLADR", 4: "ILL_ILLTRP", 5: "ILL_PRVOPC",
             6: "ILL_PRVREG", 7: "ILL_COPROC", 8: "ILL_BADSTK"}
SIG_NAMES = {1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP", 6: "SIGABRT", 7: "SIGBUS",
             8: "SIGFPE", 9: "SIGKILL", 10: "SIGUSR1", 11: "SIGSEGV", 12: "SIGUSR2", 13: "SIGPIPE", 14: "SIGALRM",
             15: "SIGTERM", 16: "SIGSTKFLT", 17: "SIGCHLD", 18: "SIGCONT", 19: "SIGSTOP", 20: "SIGTSTP",
             21: "SIGTTIN", 22: "SIGTTOU", 23: "SIGURG", 24: "SIGXCPU", 25: "SIGXFSZ", 26: "SIGVTALRM",
             27: "SIGPROF", 28: "SIGWINCH", 29: "SIGIO", 30: "SIGPWR", 31: "SIGSYS"}
FAULT_SIGNALS = (4, 5, 7, 8, 11)


def sig_name(no):
    return SIG_NAMES.get(no, "SIG%d" % no if no else "")


def si_code_name(signo, code):
    if code <= 0 or code == 0x80: return SI_CODES.get(code, str(code))
    table = {11: SEGV_CODES, 7: BUS_CODES, 8: FPE_CODES, 4: ILL_CODES}.get(signo, {})
    return table.get(code, str(code))


def decode_siginfo(desc):
    """siginfo_t (64-bit): signo, errno, code, code_name, and for a sent signal the sender pid/uid,
    for a fault the address. 'sent' = si_code <= 0 or SI_KERNEL (kill(), tgkill(), raise(), abort())."""
    if len(desc) < 32: return {}
    signo, errno, code = struct.unpack_from("<iii", desc, 0)
    d = dict(no=signo, name=sig_name(signo), errno=errno, code=code, code_name=si_code_name(signo, code))
    if code <= 0:
        d["sender_pid"], d["sender_uid"] = struct.unpack_from("<iI", desc, 16)
    if signo in FAULT_SIGNALS and code > 0:
        d["addr"] = struct.unpack_from("<Q", desc, 16)[0]
    return d


def decode_auxv(desc):
    out = []
    for i in range(0, len(desc) - 15, 16):
        k, v = struct.unpack_from("<QQ", desc, i)
        if k == 0: break
        out.append((k, v))
    return out


AT_NAMES = {3: "AT_PHDR", 6: "AT_PAGESZ", 7: "AT_BASE", 9: "AT_ENTRY", 11: "AT_UID", 12: "AT_EUID", 13: "AT_GID",
            14: "AT_EGID", 15: "AT_PLATFORM", 16: "AT_HWCAP", 17: "AT_CLKTCK", 23: "AT_SECURE", 25: "AT_RANDOM",
            26: "AT_HWCAP2", 31: "AT_EXECFN", 33: "AT_SYSINFO_EHDR", 51: "AT_MINSIGSTKSZ"}


def decode_nt_file(desc):
    """NT_FILE: [(start, end, file offset in bytes, path)]"""
    if len(desc) < 16: return []
    count, page = struct.unpack_from("<QQ", desc, 0)
    ents = []; p = 16
    for i in range(count):
        s, e, o = struct.unpack_from("<QQQ", desc, p); p += 24; ents.append([s, e, o * page])
    names = desc[p:].split(b"\0")
    for i, en in enumerate(ents):
        en.append(names[i].decode("utf-8", "replace") if i < len(names) else "")
    return [tuple(e) for e in ents]


def parse_core(f):
    """Everything in a core's notes and program headers, from an open file. Pure Python, no gdb.
    Returns dict(machine, arch, threads {lwp: …}, thread_order [lwp…], prpsinfo, siginfo, auxv, files, loads)."""
    f.seek(0); h = f.read(64)
    if h[:4] != b"\x7fELF": raise ValueError("not an ELF file")
    if h[4] != 2 or h[5] != 1: raise ValueError("only 64-bit little-endian cores are read")
    etype, mach = struct.unpack_from("<HH", h, 0x10)
    if etype != 4: raise ValueError("ELF type %d is not a core" % etype)
    phoff, = struct.unpack_from("<Q", h, 0x20)
    phsz, phn = struct.unpack_from("<HH", h, 0x36)
    if phn == PN_XNUM:   # more program headers than fit: the real count is section header 0's sh_info
        shoff, = struct.unpack_from("<Q", h, 0x28)
        f.seek(shoff + 44); phn, = struct.unpack("<I", f.read(4))
    f.seek(phoff); ph = f.read(phsz * phn)
    res = dict(machine=mach, arch=ARCH_NAME.get(mach, "machine %d" % mach), threads={}, thread_order=[],
               prpsinfo={}, siginfo={}, auxv=[], files=[], loads=[], dbcanvas=None)
    for i in range(phn):
        ptype, pflags, off, vaddr, paddr, filesz, memsz, align = struct.unpack_from("<IIQQQQQQ", ph, i * phsz)
        if ptype == PT_LOAD:
            res["loads"].append(dict(vaddr=vaddr, memsz=memsz, filesz=filesz, offset=off, flags=pflags))
        if ptype != PT_NOTE: continue
        f.seek(off); blob = f.read(filesz); cur = None
        for name, ty, desc in iter_notes(blob):
            if ty == NT_PRSTATUS and name == b"CORE":
                cur = decode_prstatus(mach, desc)
                if cur["lwp"] not in res["threads"]: res["thread_order"].append(cur["lwp"])
                res["threads"][cur["lwp"]] = cur
            elif ty == NT_ARM_TLS and cur is not None and len(desc) >= 8:
                cur["tls"] = struct.unpack_from("<Q", desc, 0)[0]
            elif ty == NT_PRPSINFO and name == b"CORE":
                res["prpsinfo"] = decode_prpsinfo(desc)
            elif ty == NT_SIGINFO:
                if not res["siginfo"]: res["siginfo"] = decode_siginfo(desc)
                if cur is not None: cur["siginfo"] = decode_siginfo(desc)
            elif ty == NT_AUXV:
                res["auxv"] = decode_auxv(desc); res["auxv_raw"] = bytes(desc)
            elif ty == NT_FILE:
                res["files"] = decode_nt_file(desc)
            elif ty == NT_DBCANVAS and name == b"DBCANVAS":
                try:
                    res["dbcanvas"] = json.loads(desc.rstrip(b"\0").decode("utf-8"))
                except Exception as ex:
                    res["dbcanvas"] = {"error": str(ex)}
    meta = res["dbcanvas"] or {}
    for tid in meta.get("synthesized") or []:
        if tid in res["threads"]:
            res["threads"][tid]["synth"] = True   # registers from /proc/PID/task/TID/syscall
    # a writer's NT_SIGINFO notes carry no signal (si_signo 0): no signal, not "signal 0"
    if res["siginfo"] and not res["siginfo"].get("no"):
        res["siginfo"] = {}
    return res


def core_info():
    """parse_core() of the core gdb has open, cached per core"""
    c = dbc_cache()
    if "core_info" not in c:
        p = core_path()
        if not p: raise RuntimeError("no core file open in gdb")
        with open(p, "rb") as f:
            c["core_info"] = parse_core(f)
    return c["core_info"]


def core_threads():
    """(machine, {lwp: thread}) like the lab scripts"""
    ci = core_info()
    return ci["machine"], ci["threads"]


def thread_pointers():
    """{lwp: thread pointer}: x86-64 fs_base from NT_PRSTATUS, arm64 tpidr_el0 from NT_ARM_TLS"""
    return dict((l, t["tls"]) for l, t in core_threads()[1].items() if t.get("tls"))


def argv_from_stack(read, execfn, auxv_raw, window=256 * 1024):
    """(argv, envp) read from the process's initial stack, without symbols: the auxiliary vector
    (NT_AUXV) is found in memory just below the strings (AT_EXECFN points into them); above it lie
    envp[] + NULL, below that argv[] + NULL and argc. Strings are read from the core.
    READ(addr, n) → bytes. Returns (None, None) when not found."""
    if not execfn or not auxv_raw or len(auxv_raw) < 32: return None, None
    needle = auxv_raw[:min(len(auxv_raw), 64)]
    page = 4096
    hi = (execfn + page) & ~(page - 1)
    lo = max(hi - window, page)
    # read page by page from the top, keep the contiguous readable run that ends at HI
    chunks = []; a = hi - page
    while a >= lo:
        try:
            chunks.insert(0, read(a, page)); a -= page
        except Exception:
            break
    base = a + page
    mem = b"".join(chunks)
    k = mem.rfind(needle)
    if k < 0: return None, None
    A = base + k

    def q(addr):
        o = addr - base
        if o < 0 or o + 8 > len(mem): raise ValueError("out of window")
        return struct.unpack_from("<Q", mem, o)[0]

    def s(addr):
        o = addr - base
        if 0 <= o < len(mem):
            return mem[o:o + 8192].split(b"\0", 1)[0].decode("utf-8", "replace")
        return read_cstr(read, addr, 4096)
    try:
        p = A - 8
        if q(p) != 0: return None, None
        envp = []; p -= 8
        while q(p) != 0 and len(envp) < 8192:
            envp.insert(0, q(p)); p -= 8
        argv = []; p -= 8
        while len(argv) < 8192:
            v = q(p)
            if v == len(argv): break
            argv.insert(0, v); p -= 8
        else:
            return None, None
    except ValueError:
        return None, None
    return [s(x) for x in argv], [s(x) for x in envp]
