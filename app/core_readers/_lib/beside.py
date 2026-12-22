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


# "Killed by PID: 23141, UID: 0" (Valkey / Redis crash report), after "crashed by signal: 6"
_KILLED_BY = re.compile(r"Killed by PID:\s*(\d+)(?:,\s*UID:\s*(\d+))?")
_JOURNAL_PID = re.compile(r"\[(\d+)\]:|^\s*(\d+):[MCSX] ")


def journal_killed_by(text, pid=None):
    """(sender pid, uid or None, the line) from a crash report in the journal beside the core, the
    last one of this pid when lines carry it (`valkey-server[17377]:` or `17377:M`); else None"""
    found = None
    for ln in (text or "").splitlines():
        m = _KILLED_BY.search(ln)
        if not m: continue
        if pid:
            p = _JOURNAL_PID.search(ln)
            pids = [int(x) for x in (p.groups() if p else ()) if x]
            if pids and int(pid) not in pids and not re.search(r"\b%d:[MCSX] " % int(pid), ln):
                continue
        found = (int(m.group(1)), int(m.group(2)) if m.group(2) else None, ln.strip())
    return found


def beside_killed_by(pid=None):
    """journal_killed_by() over journal.txt beside the core: ((sender, uid, line), file) or (None, why)"""
    d = beside_dir()
    if not d: return None, "no files beside the core"
    for rel in ("journal.txt", "error.log", "valkey.log"):
        p = os.path.join(d, rel)
        if os.path.isfile(p):
            try:
                k = journal_killed_by(_read(p), pid)
            except Exception:
                k = None
            if k: return k, rel
    return None, "no crash report naming a sender beside the core"


# systemd-coredump: core.<comm>.<uid>.<boot id>.<pid>.<usec since the epoch>[.zst|.lz4|.xz]
_SDC_NAME = re.compile(r"^core\.[^/]*\.\d+\.[0-9a-f]{32}\.(\d+)\.(\d{13,17})(?:\.(?:zst|lz4|xz|gz))?$")


def systemd_core_time(name):
    """(pid, unix seconds) from a systemd-coredump file name, else None: the moment the kernel
    called systemd-coredump, which no copy of the file changes"""
    m = _SDC_NAME.match(os.path.basename(name or ""))
    if not m: return None
    return int(m.group(1)), int(m.group(2)) / 1e6


def systemd_core_upper(name):
    """(unix seconds, whole) as an upper bound on when the core was taken, from a systemd-coredump
    file name, else None. The name carries microseconds, but systemd fills them from the kernel's
    %t, which is whole seconds (…636000000): the crash was then up to a second after it, so a
    whole-second stamp bounds at the next second, never before what the core itself recorded."""
    r = systemd_core_time(name)
    if not r: return None
    m = _SDC_NAME.match(os.path.basename(name or ""))
    whole = int(m.group(2)) % 1000000 == 0
    return r[1] + (1.0 if whole else 0.0), whole


def parse_taken_by(text):
    """the take's record beside the core (taken-by.txt: key=value lines) -> dict with ints (pure)"""
    out = {}
    for ln in (text or "").splitlines():
        k, sep, v = ln.partition("=")
        if not sep: continue
        v = v.strip()
        out[k.strip()] = int(v) if v.isdigit() else v
    return out


def taken_by_dbcanvas(tb, pid, sender, core_name=None):
    """the take record (taken-by.txt) says DBCanvas sent this abort: same pid, same sender (pure).
    The pid is the core's own (NT_PRPSINFO), or the one systemd-coredump put in the file name: the
    pid in the init namespace, which is what a take sees when it runs outside the server's pid
    namespace."""
    if not (bool(tb) and tb.get("by") == "dbcanvas" and tb.get("kind") == "abort"): return False
    if sender is not None and tb.get("sender") != sender: return False
    pids = {pid}
    r = systemd_core_time(core_name) if core_name else None
    if r: pids.add(r[0])
    return tb.get("pid") in pids


def beside_taken_by():
    """(record, file) of a core DBCanvas took (its abort), or (None, why)"""
    d = beside_dir()
    if not d: return None, "no files beside the core"
    p = os.path.join(d, "taken-by.txt")
    if not os.path.isfile(p): return None, "no taken-by.txt beside the core"
    try:
        return parse_taken_by(_read(p)), "taken-by.txt"
    except Exception as ex:
        return None, str(ex)
