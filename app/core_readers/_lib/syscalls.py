# _lib/syscalls.py: which system call a thread is in, decoded from the saved registers
# (x86-64: orig_rax + rdi rsi rdx r10 r8 r9; arm64: x8 + x0..x5), with the arm64 crash-core
# caveat, and the absolute deadlines of sleeping threads (upper bounds of "now").
# requires: base, elfcore
import struct

SYS_ARM64 = {0: "io_setup", 2: "io_submit", 4: "io_getevents", 17: "getcwd", 20: "epoll_create1", 21: "epoll_ctl",
             22: "epoll_pwait", 25: "fcntl", 29: "ioctl", 32: "flock", 35: "unlinkat", 38: "renameat", 46: "ftruncate",
             47: "fallocate", 56: "openat", 57: "close", 59: "pipe2", 61: "getdents64", 62: "lseek", 63: "read",
             64: "write", 65: "readv", 66: "writev", 67: "pread64", 68: "pwrite64", 69: "preadv", 70: "pwritev",
             71: "sendfile", 72: "pselect6", 73: "ppoll", 79: "newfstatat", 80: "fstat", 81: "sync", 82: "fsync",
             83: "fdatasync", 84: "sync_file_range", 93: "exit", 94: "exit_group", 98: "futex", 101: "nanosleep",
             113: "clock_gettime", 115: "clock_nanosleep", 124: "sched_yield", 128: "restart_syscall", 129: "kill",
             130: "tkill", 131: "tgkill", 133: "rt_sigsuspend", 134: "rt_sigaction", 135: "rt_sigprocmask",
             137: "rt_sigtimedwait", 198: "socket", 200: "bind", 201: "listen", 202: "accept", 203: "connect",
             206: "sendto", 207: "recvfrom", 211: "sendmsg", 212: "recvmsg", 214: "brk", 215: "munmap", 220: "clone",
             221: "execve", 222: "mmap", 226: "mprotect", 233: "madvise", 242: "accept4", 243: "recvmmsg",
             260: "wait4", 267: "syncfs", 269: "sendmmsg", 285: "copy_file_range", 291: "statx",
             292: "io_pgetevents", 422: "futex_time64", 425: "io_uring_setup", 426: "io_uring_enter",
             435: "clone3", 441: "epoll_pwait2", 449: "futex_waitv",
             19: "eventfd2", 23: "dup", 24: "dup3", 26: "inotify_init1", 27: "inotify_add_watch", 34: "mkdirat",
             37: "linkat", 48: "faccessat", 49: "chdir", 78: "readlinkat", 88: "utimensat", 95: "waitid",
             96: "set_tid_address", 99: "set_robust_list", 160: "uname", 163: "getrlimit", 165: "getrusage",
             167: "prctl", 169: "gettimeofday", 172: "getpid", 173: "getppid", 174: "getuid", 178: "gettid",
             199: "socketpair", 204: "getsockname", 205: "getpeername", 208: "setsockopt", 209: "getsockopt",
             210: "shutdown", 216: "mremap", 227: "msync", 232: "mincore", 261: "prlimit64", 276: "renameat2",
             278: "getrandom", 279: "memfd_create", 281: "execveat", 424: "pidfd_send_signal", 434: "pidfd_open",
             437: "openat2", 439: "faccessat2"}
SYS_X64 = {0: "read", 1: "write", 2: "open", 3: "close", 4: "stat", 5: "fstat", 7: "poll", 8: "lseek", 9: "mmap",
           10: "mprotect", 11: "munmap", 12: "brk", 13: "rt_sigaction", 14: "rt_sigprocmask", 16: "ioctl",
           17: "pread64", 18: "pwrite64", 19: "readv", 20: "writev", 23: "select", 24: "sched_yield", 28: "madvise",
           32: "dup", 34: "pause", 35: "nanosleep", 40: "sendfile", 41: "socket", 42: "connect", 43: "accept",
           44: "sendto", 45: "recvfrom", 46: "sendmsg", 47: "recvmsg", 49: "bind", 50: "listen", 56: "clone",
           59: "execve", 60: "exit", 61: "wait4", 62: "kill", 72: "fcntl", 73: "flock", 74: "fsync", 75: "fdatasync",
           76: "truncate", 77: "ftruncate", 82: "rename", 87: "unlink", 128: "rt_sigtimedwait", 130: "rt_sigsuspend",
           162: "sync", 200: "tkill", 202: "futex", 206: "io_setup", 208: "io_getevents", 209: "io_submit",
           217: "getdents64", 219: "restart_syscall", 228: "clock_gettime", 230: "clock_nanosleep", 231: "exit_group",
           232: "epoll_wait", 234: "tgkill", 257: "openat", 263: "unlinkat", 270: "pselect6", 271: "ppoll",
           277: "sync_file_range", 281: "epoll_pwait", 285: "fallocate", 288: "accept4", 293: "pipe2", 295: "preadv",
           296: "pwritev", 299: "recvmmsg", 306: "syncfs", 307: "sendmmsg", 326: "copy_file_range", 332: "statx",
           333: "io_pgetevents", 425: "io_uring_setup", 426: "io_uring_enter", 435: "clone3", 441: "epoll_pwait2",
           449: "futex_waitv",
           6: "lstat", 15: "rt_sigreturn", 21: "access", 22: "pipe", 25: "mremap", 26: "msync", 27: "mincore",
           33: "dup2", 39: "getpid", 48: "shutdown", 51: "getsockname", 52: "getpeername", 53: "socketpair",
           54: "setsockopt", 55: "getsockopt", 57: "fork", 58: "vfork", 63: "uname", 78: "getdents", 79: "getcwd",
           80: "chdir", 83: "mkdir", 84: "rmdir", 85: "creat", 86: "link", 88: "symlink", 89: "readlink",
           90: "chmod", 92: "chown", 95: "umask", 96: "gettimeofday", 97: "getrlimit", 98: "getrusage",
           99: "sysinfo", 101: "ptrace", 102: "getuid", 104: "getgid", 107: "geteuid", 110: "getppid",
           131: "sigaltstack", 157: "prctl", 158: "arch_prctl", 186: "gettid", 201: "time",
           203: "sched_setaffinity", 204: "sched_getaffinity", 213: "epoll_create", 218: "set_tid_address",
           229: "clock_getres", 233: "epoll_ctl", 247: "waitid", 254: "inotify_add_watch", 258: "mkdirat",
           262: "newfstatat", 264: "renameat", 267: "readlinkat", 273: "set_robust_list", 280: "utimensat",
           284: "eventfd", 290: "eventfd2", 291: "epoll_create1", 292: "dup3", 294: "inotify_init1",
           302: "prlimit64", 309: "getcpu", 316: "renameat2", 318: "getrandom", 319: "memfd_create",
           322: "execveat", 424: "pidfd_send_signal", 434: "pidfd_open", 437: "openat2", 439: "faccessat2"}

# calls whose first argument is a file descriptor
FD_ARG0 = set(("read write readv writev pread64 pwrite64 preadv pwritev fsync fdatasync sync_file_range fallocate "
               "ftruncate lseek fstat flock fcntl ioctl recvfrom sendto recvmsg sendmsg recvmmsg sendmmsg accept accept4 "
               "connect close syncfs getdents64 io_uring_enter epoll_wait epoll_pwait epoll_pwait2 sendfile "
               "copy_file_range").split())
# calls that only make sense on a file (a wait in them is a disk wait)
DISK_CALLS = set("pread64 pwrite64 preadv pwritev fsync fdatasync sync_file_range fallocate ftruncate syncfs sync "
                 "copy_file_range openat open unlinkat rename renameat truncate statx newfstatat getdents64".split())
# calls that may be on a file, a pipe or a socket
RW_CALLS = set("read write readv writev sendfile".split())
NET_CALLS = set("recvfrom sendto recvmsg sendmsg recvmmsg sendmmsg accept accept4 connect".split())
POLL_CALLS = set("poll ppoll select pselect6 epoll_wait epoll_pwait epoll_pwait2".split())
SLEEP_CALLS = set("nanosleep clock_nanosleep pause rt_sigsuspend rt_sigtimedwait".split())
AIO_CALLS = set("io_getevents io_pgetevents io_uring_enter".split())
CHILD_CALLS = set("vfork wait4 waitid".split())   # waits for a child process (vfork: until it execs or exits)

FUTEX_OPS = {0: "WAIT", 1: "WAKE", 2: "FD", 3: "REQUEUE", 4: "CMP_REQUEUE", 5: "WAKE_OP", 6: "LOCK_PI", 7: "UNLOCK_PI",
             8: "TRYLOCK_PI", 9: "WAIT_BITSET", 10: "WAKE_BITSET", 11: "WAIT_REQUEUE_PI", 12: "CMP_REQUEUE_PI",
             13: "LOCK_PI2"}

SVC_ARM64 = b"\x01\x00\x00\xd4"
SYSCALL_X64 = b"\x0f\x05"


def sysname(mach, nr):
    if nr is None: return "?"
    t = SYS_ARM64 if mach == EM_AARCH64 else SYS_X64
    return t.get(nr, "syscall_%d" % nr)


def syscall_state(mach, pc, read=None):
    """'' (user code), 'in' (pc just after the syscall instruction: blocked in the kernel, or the call
    had just returned) or 'restart' (pc on the instruction: interrupted, will restart, arguments
    intact). READ(addr, n) → bytes; default reads the core through gdb."""
    read = read or rd
    if mach == EM_AARCH64: ins, n = SVC_ARM64, 4
    elif mach == EM_X86_64: ins, n = SYSCALL_X64, 2
    else: return ""
    for at, st in ((pc - n, "in"), (pc, "restart")):
        try:
            if read(at, n) == ins: return st
        except Exception:
            pass
    return ""


def first_arg_reliable(mach, state, synth):
    """(bool, why). arm64: x0 is the first argument AND the return value, and orig_x0 is not saved in
    a core: when pc is past the svc (state 'in') of a kernel-written core, x0 may already hold the
    return value (-EINTR, -ERESTARTSYS, a byte count) and the fd is lost; x1..x5 survive. A thread
    synthesized from /proc/PID/task/TID/syscall (no-stop core writer) has the exact x0. x86-64: rdi
    survives the return (rax takes it), orig_rax keeps the number."""
    if mach != EM_AARCH64: return True, ""
    if synth: return True, "registers from /proc/PID/task/TID/syscall (thread not stoppable); arguments exact"
    if state == "restart": return True, "pc on the svc: interrupted call, arguments intact"
    return False, ("arm64: x0 is both the first argument and the return value and orig_x0 is not in the core; "
                   "pc is past the svc, so x0 may be the call's return value: the fd is not known from registers")


def call_kind(name):
    if name in DISK_CALLS: return "disk"
    if name in RW_CALLS: return "rw"
    if name in NET_CALLS: return "net"
    if name in POLL_CALLS: return "poll"
    if name in SLEEP_CALLS: return "sleep"
    if name in AIO_CALLS: return "aio"
    if name in CHILD_CALLS: return "child"
    if name in ("futex", "futex_waitv", "futex_time64"): return "futex"
    return "other"


def decode_syscall(mach, t, state, read=None):
    """Describe the call a thread is in. T: a thread from core_threads(); STATE from syscall_state().
    Returns dict(name, kind, fd (int or None), fd_reliable, caveat, args_text, path, len, offset,
    futex{uaddr, op, op_name, clock, timeout_abs}, deadline)."""
    read = read or rd
    a = list(t.get("args") or [0] * 6) + [0] * 6
    name = sysname(mach, t.get("nr"))
    ok, why = first_arg_reliable(mach, state, t.get("synth"))
    d = dict(name=name, kind=call_kind(name), nr=t.get("nr"), fd=None, fd_reliable=ok, caveat="" if ok else why,
             args=[int(x) for x in a[:6]])
    parts = []
    if name in FD_ARG0:
        if ok:
            d["fd"] = s32(a[0]); parts.append("fd %d" % d["fd"])
        else:
            parts.append("fd ? (x0=%d)" % s64(a[0]))
        if name in ("pwrite64", "pread64"):
            d["len"], d["offset"] = a[2], a[3]; parts.append("%d bytes at offset %d" % (a[2], a[3]))
        elif name in ("write", "read", "recvfrom", "sendto"):
            d["len"] = a[2]; parts.append("%d bytes" % a[2])
        elif name == "fallocate":
            d["mode"], d["offset"], d["len"] = a[1], a[2], a[3]
            parts.append("mode %d offset %d len %d" % (a[1], a[2], a[3]))
        elif name == "ftruncate":
            parts.append("length %d" % a[1])
        elif name in ("preadv", "pwritev"):
            d["offset"] = a[3]; parts.append("%d iovecs at offset %d" % (a[2], a[3]))
    elif name in ("openat", "open"):
        pa = a[1] if name == "openat" else a[0]
        p = read_cstr(read, pa, 512) if pa else None
        if p == "?": p = None
        d["path"] = p
        fl = a[2] if name == "openat" else a[1]
        parts.append("path %s flags 0x%x" % (p if p is not None else "(unreadable 0x%x)" % pa, fl))
        if name == "openat" and s32(a[0]) != -100 and ok: parts.insert(0, "dirfd %d" % s32(a[0]))
    elif name in ("futex", "futex_time64"):
        op = a[1] & 0x7f
        fx = dict(uaddr=a[0] if ok else None, op=op, op_name=FUTEX_OPS.get(op, str(op)),
                  clock="realtime" if a[1] & 256 else "monotonic", private=bool(a[1] & 128), timeout_abs=None)
        if a[3] and op in (0, 9, 11):
            try:
                s, ns = struct.unpack("<qq", read(a[3], 16))
                if op in (9, 11):
                    fx["timeout_abs"] = s + ns / 1e9; parts.append("deadline %s %.6f" % (fx["clock"], s + ns / 1e9))
                else:
                    fx["timeout_rel"] = s + ns / 1e9; parts.append("timeout %.3f s" % (s + ns / 1e9))
            except Exception:
                pass
        parts.insert(0, "%s 0x%x" % (fx["op_name"], a[0]) if ok else "%s (uaddr lost: x0=%d)" % (fx["op_name"], s64(a[0])))
        d["futex"] = fx
    elif name in ("ppoll", "poll"):
        n = min(a[1], 16); fds = []
        try:
            blob = read(a[0], 8 * n)
            fds = [struct.unpack_from("<i", blob, 8 * i)[0] for i in range(n)]
        except Exception:
            pass
        d["poll_fds"] = fds; parts.append("fds %s" % ",".join(str(x) for x in fds) if fds else "%d fds" % a[1])
    elif name == "clock_nanosleep":
        try:
            s, ns = struct.unpack("<qq", read(a[2], 16))
            if a[1] & 1:
                d["deadline"] = dict(clock="realtime" if a[0] == 0 else "monotonic" if a[0] in (1, 7) else "clock %d" % a[0],
                                     abs=s + ns / 1e9)
                parts.append("until %s %.6f" % (d["deadline"]["clock"], s + ns / 1e9))
            else:
                parts.append("for %.3f s" % (s + ns / 1e9))
        except Exception:
            pass
    elif name in ("io_getevents", "io_pgetevents"):
        parts.append("aio ctx 0x%x min %d nr %d" % (a[0], a[1], a[2]))
    elif name == "rt_sigtimedwait":
        parts.append("waiting for a signal")
    elif name == "vfork":
        parts.append("parent suspended until the child execs or exits")
    elif name in ("wait4", "waitid"):
        parts.append("waiting for child pid %d" % s32(a[0 if name == "wait4" else 1]))
    d["args_text"] = ", ".join(parts)
    return d


def deadlines(mach, threads, read=None):
    """Absolute deadlines of sleeping threads, each an UPPER bound of the core's 'now' (a deadline
    still pending is in the future): ([(t, lwp, what)] monotonic, [(t, lwp, what)] realtime), sorted.
    futex(FUTEX_WAIT_BITSET) 4th argument (CLOCK_REALTIME when op has bit 256), clock_nanosleep with
    TIMER_ABSTIME. Uses x1..x3 only, so arm64 crash cores keep them."""
    read = read or rd
    mono = []; real = []
    for l, t in threads.items():
        st = syscall_state(mach, t["pc"], read)
        if not st: continue
        nm = sysname(mach, t["nr"]); a = t["args"]
        try:
            if nm in ("futex", "futex_time64") and (a[1] & 0x7f) in (9, 11) and a[3]:
                s, ns = struct.unpack("<qq", read(a[3], 16))
                if s > 0: (real if a[1] & 256 else mono).append((s + ns / 1e9, l, "futex wait deadline"))
            elif nm == "clock_nanosleep" and (a[1] & 1) and a[2]:
                s, ns = struct.unpack("<qq", read(a[2], 16))
                if s > 0:
                    if a[0] == 0: real.append((s + ns / 1e9, l, "clock_nanosleep(CLOCK_REALTIME, TIMER_ABSTIME)"))
                    elif a[0] in (1, 7): mono.append((s + ns / 1e9, l, "clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME)"))
        except Exception:
            pass
    return sorted(mono), sorted(real)


def thread_syscall(lwp=None, t=None):
    """decode_syscall() for one thread of the open core, or None when it is in user code"""
    mach, thr = core_threads()
    t = t or thr[lwp]
    st = syscall_state(mach, t["pc"])
    if not st: return None
    d = decode_syscall(mach, t, st); d["state"] = st
    return d


def clock_offset(wall_lower, wall_upper, steady_lower, steady_upper):
    """Bounds of (wall − monotonic) at the core, from the newest stamps (lower bounds of now) and
    the earliest pending deadlines (upper bounds of now) of each clock:
        lo = newest wall stamp − earliest monotonic deadline
        hi = earliest wall deadline − newest steady stamp
    (wall_now ≥ wall_lower and steady_now ≤ steady_upper ⇒ offset ≥ lo; likewise hi). Pairing one
    deadline of each clock instead is wrong by the difference of the two sleeps' remaining times
    (30 s off on the lab's crash core). Returns (lo, hi), either None when a bound is missing."""
    lo = (wall_lower - steady_upper) if (wall_lower is not None and steady_upper is not None) else None
    hi = (wall_upper - steady_lower) if (wall_upper is not None and steady_lower is not None) else None
    return lo, hi
