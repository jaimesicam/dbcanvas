# _lib/beside.py: files collected beside the core (DBC_BESIDE = a directory). What the core cannot
# hold: /proc/PID/fd (fd → file) and /proc/PID/task/*/syscall (the exact x0 on arm64).
# Accepted layouts are listed in _lib/README.md.
# requires: base
import os, re

FD_FILES = ("proc/fd.txt", "proc-fd.txt", "proc_fd.txt", "fd.txt", "fd.list", "proc/fd.list")
FD_DIRS = ("proc/fd", "fd")
SYSCALL_FILES = ("proc/task-syscall.txt", "task-syscall.txt", "task_syscall.txt", "proc-task-syscall.txt", "syscall.txt")


def beside_dir():
    d = dbc_flag("DBC_BESIDE")
    if d and os.path.isdir(str(d)): return str(d)
    return None


_FD_LINE = re.compile(r"(?:^|\s)(\d+)\s+->\s+(.+?)\s*$")


def parse_fd_listing(text):
    """{fd: target} from `ls -l /proc/PID/fd` output, `N -> target` lines, or `N target` lines"""
    out = {}
    for ln in text.splitlines():
        ln = ln.rstrip()
        if not ln or ln.startswith(("total ", "#")): continue
        m = _FD_LINE.search(ln)
        if m:
            out[int(m.group(1))] = m.group(2); continue
        m = re.match(r"^\s*(\d+)\s+(\S.*)$", ln)
        if m: out[int(m.group(1))] = m.group(2).strip()
    return out


def parse_task_syscall(text):
    """{tid: dict(nr, args[6], sp, pc) | dict(running=True)} from lines 'TID NR A0 … A5 SP PC'
    (the content of /proc/PID/task/TID/syscall prefixed with the tid), '-1 SP PC' when blocked
    outside a call, 'running' when on CPU."""
    out = {}
    for ln in text.splitlines():
        p = ln.split()
        if len(p) < 2 or not p[0].isdigit(): continue
        tid = int(p[0])
        if p[1] == "running": out[tid] = dict(running=True); continue
        try:
            nr = int(p[1], 0)
        except ValueError:
            continue
        if nr < 0 or len(p) < 10:
            out[tid] = dict(nr=nr, args=[], sp=int(p[-2], 0) if len(p) >= 4 else 0, pc=int(p[-1], 0) if len(p) >= 4 else 0)
            continue
        out[tid] = dict(nr=nr, args=[int(x, 0) for x in p[2:8]], sp=int(p[8], 0), pc=int(p[9], 0))
    return out


def _section(text, head_pat):
    """lines of a '### <head>' section of a combined truth file (lab 10-truth.sh layout)"""
    m = re.search(r"^###\s*" + head_pat + r".*$", text, re.M)
    if not m: return None
    rest = text[m.end():]
    n = re.search(r"^###", rest, re.M)
    return rest[:n.start()] if n else rest


def _read(p, limit=8 << 20):
    with open(p, "rb") as f:
        return f.read(limit).decode("utf-8", "replace")


def beside_fds():
    """({fd: target}, source) or (None, why)"""
    d = beside_dir()
    if not d: return None, "no files beside the core (DBC_BESIDE not set)"
    for rel in FD_DIRS:
        p = os.path.join(d, rel)
        if os.path.isdir(p):
            out = {}
            for n in os.listdir(p):
                if n.isdigit():
                    try: out[int(n)] = os.readlink(os.path.join(p, n))
                    except OSError: pass
            if out: return out, rel + "/ (symbolic links)"
    for rel in FD_FILES:
        p = os.path.join(d, rel)
        if os.path.isfile(p):
            m = parse_fd_listing(_read(p))
            if m: return m, rel
    for n in sorted(os.listdir(d)):
        p = os.path.join(d, n)
        if not os.path.isfile(p) or not n.endswith((".txt", ".log")): continue
        try:
            sec = _section(_read(p), r"/proc/\S*/fd\b")
        except Exception:
            continue
        if sec:
            m = parse_fd_listing(sec)
            if m: return m, "%s (section /proc/PID/fd)" % n
    return None, "no /proc/PID/fd listing beside the core (looked for %s in %s)" % (", ".join(FD_DIRS + FD_FILES), d)


def beside_task_syscalls():
    """({tid: …}, source) or (None, why)"""
    d = beside_dir()
    if not d: return None, "no files beside the core (DBC_BESIDE not set)"
    for rel in SYSCALL_FILES:
        p = os.path.join(d, rel)
        if os.path.isfile(p):
            m = parse_task_syscall(_read(p))
            if m: return m, rel
    for n in sorted(os.listdir(d)):
        p = os.path.join(d, n)
        if not os.path.isfile(p) or not n.endswith((".txt", ".log")): continue
        try:
            sec = _section(_read(p), r"/proc/\S*/task/\S*/syscall")
        except Exception:
            continue
        if sec:
            m = parse_task_syscall(sec)
            if m: return m, "%s (section /proc/PID/task/*/syscall)" % n
    return None, "no /proc/PID/task/*/syscall listing beside the core"


def fd_kind(target):
    """file | socket | pipe | anon | deleted-file | device"""
    if target.startswith("socket:"): return "socket"
    if target.startswith("pipe:"): return "pipe"
    if target.startswith("anon_inode:"): return "anon"
    if target.endswith(" (deleted)"): return "deleted-file"
    if target.startswith("/dev/"): return "device"
    return "file"
