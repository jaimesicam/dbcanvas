# _lib/stacks.py: the call stack of every thread, unwound from the symbol table first (a second,
# small gdb with no debug information: seconds, little memory), gdb's own unwinder with full
# debuginfo only on demand (DBC_UNWIND=gdb) or when the small gdb cannot run; and a thread's
# state class from its frames and its system call.
# requires: base, elfcore, syscalls
import json, os, re, subprocess, tempfile

# The unwinder, as source: exec'd in this gdb (DBC_UNWIND=gdb) or run by a child gdb.
_UNWIND_SRC = r'''
import gdb, os
def _dbc_strip_args(n):
    if not n or n.startswith("("): return n
    s = n.rstrip()
    for suf in (" const", " volatile", " &", " &&", " noexcept"):
        if s.endswith(suf): s = s[:-len(suf)]
    if not s.endswith(")"): return n
    depth = 0
    for i in range(len(s) - 1, -1, -1):
        c = s[i]
        if c == ")": depth += 1
        elif c == "(":
            depth -= 1
            if depth == 0:
                head = s[:i]
                if head.endswith("operator"): return n
                return head
    return n
def _dbc_unwind(maxf=64):
    out = {}
    inf = gdb.selected_inferior()
    try: cur = gdb.selected_thread(); curf = gdb.selected_frame()
    except gdb.error: cur = None; curf = None
    for t in inf.threads():
        fr = []
        try:
            t.switch(); f = gdb.newest_frame(); k = 0
            while f is not None and k < maxf:
                pc = 0
                try: pc = f.pc()
                except gdb.error: pass
                try: nm = f.name()
                except gdb.error: nm = None
                lib = None
                try:
                    lib = gdb.solib_name(pc)
                    lib = os.path.basename(lib) if lib else None
                except Exception: pass
                fr.append([_dbc_strip_args(nm) if nm else "??", lib, pc])
                k += 1
                try: f = f.older()
                except gdb.error as ex:
                    fr.append(["?? unwind stopped: %s" % str(ex)[:80], None, 0]); break
        except Exception as ex:
            fr.append(["?? (%s)" % str(ex)[:80], None, 0])
        out[t.ptid[1]] = fr
    try:
        if cur is not None: cur.switch()
        if curf is not None: curf.select()
    except Exception: pass
    return out
'''

_CHILD_TAIL = r'''
import json
print("DBCSTACKS " + json.dumps(dict((str(k), v) for k, v in _dbc_unwind(%d).items())))
'''


def _unwind_in_gdb(maxf):
    ns = {}
    exec(_UNWIND_SRC, ns)
    return ns["_dbc_unwind"](maxf)


def _gdb_binary():
    try:
        p = os.readlink("/proc/self/exe")
        if "gdb" in os.path.basename(p): return p
    except Exception:
        pass
    for p in ("/usr/bin/gdb", "/usr/local/bin/gdb", "/bin/gdb"):
        if os.path.exists(p): return p
    return "gdb"


def _gdb_param(name):
    try:
        v = gdb.parameter(name)
        return v if v else None
    except Exception:
        return None


def _unwind_child(maxf, timeout):
    exe = program_path(); core = core_path()
    if not exe or not core: raise RuntimeError("program or core path unknown")
    fd, script = tempfile.mkstemp(prefix="dbc-unwind-", suffix=".py")
    try:
        with os.fdopen(fd, "w") as f:
            f.write(_UNWIND_SRC + (_CHILD_TAIL % maxf))
        cmd = [_gdb_binary(), "-q", "-batch", "-nx",
               "-iex", "set debug-file-directory /nonexistent",
               "-iex", "set debuginfod enabled off",
               "-iex", "set pagination off"]
        sr = _gdb_param("sysroot")
        if sr is not None: cmd += ["-iex", "set sysroot %s" % sr]
        sp = _gdb_param("solib-search-path")
        if sp: cmd += ["-iex", "set solib-search-path %s" % sp]
        cmd += ["-x", script, exe, core]
        p = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=timeout)
        for ln in p.stdout.decode("utf-8", "replace").splitlines():
            if ln.startswith("DBCSTACKS "):
                return dict((int(k), v) for k, v in json.loads(ln[10:]).items())
        raise RuntimeError("child gdb printed no stacks (exit %d): %s" % (p.returncode, p.stderr.decode("utf-8", "replace")[-300:]))
    finally:
        try: os.unlink(script)
        except Exception: pass


def all_stacks(maxf=64):
    """({lwp: [[function, library or None (main program), pc], …]} innermost first, how). Cached per core.
    DBC_UNWIND=gdb forces gdb's own unwinder (uses debuginfo; minutes and GBs on a big server)."""
    c = dbc_cache()
    if "stacks" in c: return c["stacks"]
    mode = str(dbc_flag("DBC_UNWIND", "symtab") or "symtab")
    how = None
    if mode != "gdb":
        try:
            with Timer() as tm:
                st = _unwind_child(maxf, int(dbc_flag("DBC_UNWIND_TIMEOUT", 300)))
            how = "symbol table (a child gdb without debug information, %d ms)" % tm.ms
        except Exception as ex:
            how = "gdb's unwinder (the symbol-table unwind failed: %s)" % dbc_errtext(ex)
            st = None
    if mode == "gdb" or st is None:
        with Timer() as tm:
            st = _unwind_in_gdb(maxf)
        how = (how or "gdb's unwinder (DBC_UNWIND=gdb)") + ", %d ms" % tm.ms
    c["stacks"] = (st, how)
    return c["stacks"]


def frame_names(frames):
    return [f[0] for f in frames]


_GLUE = re.compile(r"^(\?\?|start_thread|clone3?|__clone3?|_start|__libc_start|std::thread|std::__invoke|"
                   r"std::_Function|execute_native_thread_routine|pfs_spawn_thread|__restore_rt|_dl_)")


def top_own_frame(frames):
    """first frame in the main program (not a shared library, not ??), else the first named frame"""
    for f in frames:
        if f[1] is None and not f[0].startswith("??") and not _GLUE.match(f[0]): return f[0]
    for f in frames:
        if not f[0].startswith("??"): return f[0]
    return "??"


def has_frame(names, pat, top=None):
    r = re.compile(pat)
    return any(r.search(n) for n in (names[:top] if top else names))


def thread_state(names, sc):
    """state class of a thread from its frame names and decoded system call (None = user code):
    running, mutex, rwlock, condition, semaphore, futex, read, write, fsync, open, network, poll,
    sleep, aio, child-wait, signal-wait, syscall"""
    if sc is None: return "running"
    nm = sc["name"]; k = sc["kind"]
    if k == "futex":
        top = names[:8]
        if has_frame(top, r"pthread_cond_|__pthread_cond|cnd_wait|condition_variable"): return "condition"
        if has_frame(top, r"pthread_rwlock|__pthread_rwlock"): return "rwlock"
        if has_frame(top, r"pthread_mutex_(timed)?lock|__pthread_mutex|__lll_lock_wait|lll_lock|mtx_lock"): return "mutex"
        if has_frame(top, r"sem_(timed|clock)?wait|__new_sem_wait"): return "semaphore"
        return "futex"
    if nm in ("fsync", "fdatasync", "sync_file_range", "syncfs", "sync"): return "fsync"
    if nm in ("openat", "open"): return "open"
    if nm in ("read", "pread64", "readv", "preadv", "getdents64"): return "read"
    if nm in ("write", "pwrite64", "writev", "pwritev", "fallocate", "ftruncate", "sendfile", "copy_file_range"): return "write"
    if k == "net": return "network"
    if k == "poll": return "poll"
    if nm == "rt_sigtimedwait" or nm == "rt_sigsuspend": return "signal-wait"
    if k == "sleep": return "sleep"
    if k == "aio": return "aio"
    if k == "child": return "child-wait"
    return "syscall"


# Waits that only the stacks show (B3): who waits for the InnoDB redo log writer / flusher, and
# the binary log group-commit followers waiting for their leader. Patterns from the MySQL hang lab.
# log_write_up_to waits for the writer, or with flush_to_disk for the flusher: the frame inside it
# says which (log_wait_for_write, log_wait_for_flush). Where that one is not shown, the thread that
# is in a disk call says it.
_REDO_WRITE_WAIT = re.compile(r"^(log_wait_for_write|Log_files_.*wait|log_write_wait)")
_REDO_UP_TO = re.compile(r"^log_write_up_to")
_DISK_FRAME = re.compile(r"^(__)?(pwrite(v|64)?|write|fsync|fdatasync)$|^os_file_(fsync|flush|write|io)|^Log_file_handle::(fsync|write)")
_REDO_FLUSH_WAIT = re.compile(r"^(log_wait_for_flush|log_flush_wait)")
_GC_FOLLOWER = re.compile(r"(Commit_stage_manager|Stage_manager)::enroll_for")
_GC_LEADER = re.compile(r"MYSQL_BIN_LOG::(process_flush_stage_queue|flush_cache_to_file|sync_binlog_file|process_commit_stage_queue|finish_commit|ordered_commit)")


def frame_edges(names_by_lwp):
    """{lwp: [frame names, innermost first]} -> [(from lwp, to lwp, kind, object)] (pure)"""
    def find(rx):
        return sorted(l for l, ns in names_by_lwp.items() if any(re.match(rx, n) for n in ns))
    def on_disk(lwps):
        return any(_DISK_FRAME.match(n) for l in lwps for n in names_by_lwp[l][:6])
    writer = find(r"^log_writer$")
    flusher = find(r"^log_flusher$")
    out = []
    for l, ns in sorted(names_by_lwp.items()):
        top = ns[:12]
        if l in writer or l in flusher: continue
        on = None
        for n in top:
            if _REDO_FLUSH_WAIT.match(n): on = "flush"
            elif _REDO_WRITE_WAIT.match(n): on = "write"
            elif _REDO_UP_TO.match(n): on = "flush" if on_disk(flusher) and not on_disk(writer) else "write"
            if on: break
        if on == "write" and writer:
            out.append((l, writer[0], "condvar", "the redo log write up to its LSN (log_write_up_to): the log writer"))
        elif on == "flush" and flusher:
            out.append((l, flusher[0], "condvar", "the redo log flush (log_flusher)"))
    followers = [l for l, ns in names_by_lwp.items() if any(_GC_FOLLOWER.search(n) for n in ns[:12])]
    leaders = [l for l, ns in names_by_lwp.items() if l not in followers and any(_GC_LEADER.search(n) for n in ns)]
    if followers and len(leaders) == 1:
        for l in sorted(followers):
            out.append((l, leaders[0], "group commit", "binary log group commit: the leader's flush/sync"))
    return out
