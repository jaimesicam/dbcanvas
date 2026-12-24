#!/usr/bin/env python3
"""Unit tests for the pure helpers of app/core_readers/_lib (no gdb needed).
Run: python3 app/core_readers/_lib/tests/test_helpers.py   (or python3 -m unittest discover -s app/core_readers/_lib/tests)"""
import io, json, os, struct, sys, unittest

HERE = os.path.dirname(os.path.abspath(__file__))
LIB = os.path.dirname(HERE)
sys.path.insert(0, LIB)
import inline  # noqa: E402

NS = {"__name__": "dbc_lib_test"}
exec(compile(inline.expand("# @@LIB:mysql,beside@@\n"), "<_lib>", "exec"), NS)
L = type("L", (), {})()
for k, v in NS.items():
    setattr(L, k, v)


class FakeMem(object):
    """read(addr, n) over a dict of {base: bytes} regions"""
    def __init__(self, regions):
        self.r = regions

    def __call__(self, a, n):
        for b, data in self.r.items():
            if b <= a and a + n <= b + len(data):
                return data[a - b:a - b + n]
        raise IOError("unreadable 0x%x" % a)


def note(name, ty, desc):
    nb = name + b"\0"
    pad = lambda b: b + b"\0" * ((4 - len(b) % 4) % 4)
    return struct.pack("<III", len(nb), len(desc), ty) + pad(nb) + pad(desc)


def prstatus_x64(lwp, sig=0, regs=None):
    d = bytearray(112 + 27 * 8 + 8)
    struct.pack_into("<H", d, 12, sig); struct.pack_into("<i", d, 32, lwp)
    for k, v in (regs or {}).items():
        struct.pack_into("<Q", d, 112 + 8 * L.X64_REGS.index(k), v)
    return bytes(d)


def prstatus_a64(lwp, x, sp, pc, pstate=0x60000000):
    d = bytearray(112 + 34 * 8 + 8)
    struct.pack_into("<i", d, 32, lwp)
    regs = list(x) + [0] * (31 - len(x)) + [sp, pc, pstate]
    struct.pack_into("<34Q", d, 112, *regs)
    return bytes(d)


def make_core(mach, notes_blob):
    eh = bytearray(64)
    eh[:4] = b"\x7fELF"; eh[4] = 2; eh[5] = 1; eh[6] = 1
    struct.pack_into("<HH", eh, 0x10, 4, mach)
    struct.pack_into("<Q", eh, 0x20, 64)
    struct.pack_into("<HHH", eh, 0x34, 64, 56, 1)
    ph = struct.pack("<IIQQQQQQ", 4, 0, 64 + 56, 0, 0, len(notes_blob), 0, 4)
    return bytes(eh) + ph + notes_blob


def prpsinfo(pid, ppid, uid, fname, psargs):
    d = bytearray(136)
    struct.pack_into("<bcbb", d, 0, 0, b"R", 0, 0)
    struct.pack_into("<IIiiii", d, 16, uid, uid, pid, ppid, pid, pid)
    d[40:40 + len(fname)] = fname; d[56:56 + len(psargs)] = psargs
    return bytes(d)


def siginfo(signo, code, pid=0, uid=0, addr=None):
    d = bytearray(128)
    struct.pack_into("<iii", d, 0, signo, 0, code)
    if addr is not None: struct.pack_into("<Q", d, 16, addr)
    else: struct.pack_into("<iI", d, 16, pid, uid)
    return bytes(d)


class TestElfCore(unittest.TestCase):
    def test_x64_core(self):
        blob = note(b"CORE", L.NT_PRSTATUS, prstatus_x64(100, 6, {"orig_rax": 202, "rdi": 0x1000, "rsi": 0x80, "rip": 0x5000,
                                                                  "rsp": 0x7000, "fs_base": 0x7f0000001000, "r10": 7}))
        blob += note(b"CORE", L.NT_PRPSINFO, prpsinfo(100, 1, 27, b"mysqld", b"/usr/sbin/mysqld --user=mysql"))
        blob += note(b"CORE", L.NT_SIGINFO, siginfo(6, -6, pid=100, uid=27))
        blob += note(b"CORE", L.NT_PRSTATUS, prstatus_x64(101, 0, {"orig_rax": 0xffffffffffffffff}))
        auxv = struct.pack("<QQQQQQ", 6, 4096, 31, 0x7ffd0000ff00, 0, 0)
        blob += note(b"CORE", L.NT_AUXV, auxv)
        nf = struct.pack("<QQ", 1, 4096) + struct.pack("<QQQ", 0x400000, 0x401000, 0) + b"/usr/sbin/mysqld\0"
        blob += note(b"CORE", L.NT_FILE, nf)
        c = L.parse_core(io.BytesIO(make_core(62, blob)))
        self.assertEqual(c["arch"], "x86-64")
        self.assertEqual(c["thread_order"], [100, 101])
        t = c["threads"][100]
        self.assertEqual((t["nr"], t["args"][0], t["args"][1], t["args"][3], t["pc"], t["sp"], t["tls"], t["sig"]),
                         (202, 0x1000, 0x80, 7, 0x5000, 0x7000, 0x7f0000001000, 6))
        self.assertEqual(c["prpsinfo"]["pid"], 100); self.assertEqual(c["prpsinfo"]["fname"], "mysqld")
        self.assertEqual(c["prpsinfo"]["psargs"], "/usr/sbin/mysqld --user=mysql")
        self.assertEqual(c["siginfo"]["name"], "SIGABRT"); self.assertEqual(c["siginfo"]["code_name"], "SI_TKILL")
        self.assertEqual(c["siginfo"]["sender_pid"], 100)
        self.assertEqual(dict(c["auxv"])[31], 0x7ffd0000ff00)
        self.assertEqual(c["files"][0][3], "/usr/sbin/mysqld")

    def test_arm64_tls_and_synth(self):
        blob = note(b"CORE", L.NT_PRSTATUS, prstatus_a64(7, [11, 0x2000, 0x600, 0x5e200, 0, 0, 0, 0, 68], 0x9000, 0x4004))
        blob += note(b"LINUX", L.NT_ARM_TLS, struct.pack("<QQ", 0xffff00001000, 0))
        blob += note(b"CORE", L.NT_PRSTATUS, prstatus_a64(8, [3] + [0] * 7 + [63], 0x9100, 0x4100, pstate=0))
        c = L.parse_core(io.BytesIO(make_core(183, blob)))
        self.assertEqual(c["threads"][7]["tls"], 0xffff00001000)
        self.assertEqual(c["threads"][7]["nr"], 68)
        self.assertFalse(c["threads"][7]["synth"])
        self.assertTrue(c["threads"][8]["synth"])     # only x0..x8, sp, pc: from /proc/…/syscall

    def test_siginfo_fault(self):
        s = L.decode_siginfo(siginfo(11, 1, addr=0x10))
        self.assertEqual((s["name"], s["code_name"], s["addr"]), ("SIGSEGV", "SEGV_MAPERR", 0x10))
        self.assertNotIn("sender_pid", s)


class TestSyscalls(unittest.TestCase):
    def test_state_x64(self):
        mem = FakeMem({0x4ffe: b"\x0f\x05\x90\x90"})
        self.assertEqual(L.syscall_state(62, 0x5000, mem), "in")
        self.assertEqual(L.syscall_state(62, 0x4ffe, mem), "restart")
        self.assertEqual(L.syscall_state(62, 0x9999, mem), "")

    def test_arm64_x0_caveat(self):
        mem = FakeMem({0x4000: L.SVC_ARM64 + b"\0" * 4})
        t = dict(nr=68, args=[0xfffffffffffffffc, 0x2000, 0x600, 0x5e200, 0, 0], synth=False, pc=0x4004)
        d = L.decode_syscall(183, t, L.syscall_state(183, 0x4004, mem), mem)
        self.assertEqual(d["name"], "pwrite64"); self.assertIsNone(d["fd"]); self.assertFalse(d["fd_reliable"])
        self.assertIn("x0", d["caveat"]); self.assertEqual((d["len"], d["offset"]), (0x600, 0x5e200))
        t["synth"] = True; t["args"][0] = 11
        d = L.decode_syscall(183, t, "in", mem)
        self.assertEqual(d["fd"], 11)
        d = L.decode_syscall(183, dict(t, synth=False), "restart", mem)
        self.assertEqual(d["fd"], 11)

    def test_x64_fd_and_openat(self):
        mem = FakeMem({0x8000: b"./#innodb_temp/temp_21.ibt\0"})
        d = L.decode_syscall(62, dict(nr=1, args=[21, 0, 319, 0, 0, 0]), "in", mem)
        self.assertEqual((d["name"], d["fd"], d["len"]), ("write", 21, 319))
        d = L.decode_syscall(62, dict(nr=257, args=[0xffffff9c, 0x8000, 0x42, 0, 0, 0]), "in", mem)
        self.assertEqual(d["path"], "./#innodb_temp/temp_21.ibt"); self.assertEqual(d["kind"], "disk")

    def test_futex_and_deadlines(self):
        mem = FakeMem({0x7000: struct.pack("<qq", 3428, 535527000), 0x7100: struct.pack("<qq", 1797676469, 247907000),
                       0x3ffc: b"\x0f\x05"})
        thr = {1: dict(nr=202, args=[0x1000, 9 | 128, 0, 0x7000, 0, 0xffffffff], pc=0x3ffe),
               2: dict(nr=202, args=[0x1000, 9 | 256 | 128, 0, 0x7100, 0, 0xffffffff], pc=0x3ffe),
               3: dict(nr=230, args=[1, 1, 0x7000, 0, 0, 0], pc=0x3ffe)}
        mono, real = L.deadlines(62, thr, mem)
        self.assertEqual([round(m[0], 3) for m in mono], [3428.536, 3428.536])
        self.assertEqual(round(real[0][0], 3), 1797676469.248)
        d = L.decode_syscall(62, thr[2], "in", mem)
        self.assertEqual(d["futex"]["clock"], "realtime"); self.assertEqual(d["futex"]["uaddr"], 0x1000)

    def test_tables(self):
        self.assertEqual(L.sysname(62, 58), "vfork"); self.assertEqual(L.call_kind("vfork"), "child")
        self.assertEqual(L.sysname(183, 178), "gettid")
        self.assertEqual(L.thread_state([], dict(name="vfork", kind="child")), "child-wait")

    def test_clock_offset(self):
        lo, hi = L.clock_offset(1797676438.289, 1797676469.248, 3413.309, 3428.536)
        self.assertAlmostEqual(lo, 1797673009.753, 3); self.assertAlmostEqual(hi, 1797673055.939, 3)
        self.assertEqual(L.clock_offset(None, None, None, None), (None, None))


class TestTls(unittest.TestCase):
    def test_best_offset(self):
        self.assertEqual(L.best_offset({8: 3, -8: 3, 16: 1}), 8)
        self.assertIsNone(L.best_offset({}))

    def test_slot_scan_arm64_and_x64(self):
        thds = {0xaaaa000010, 0xaaaa000020}
        mem = FakeMem({0x10000: b"\0" * 0x18 + struct.pack("<Q", 0xaaaa000010) + b"\0" * (0x4000 - 0x20),
                       0x20000: b"\0" * 0x18 + struct.pack("<Q", 0xaaaa000020) + b"\0" * (0x4000 - 0x20)})
        thr = {1: dict(tls=0x10000), 2: dict(tls=0x20000), 3: dict(tls=0)}
        hits, off, n = L.tls_slot_scan(183, thr, thds, mem)
        self.assertEqual((off, n, hits), (0x18, 2, {1: 0xaaaa000010, 2: 0xaaaa000020}))
        mem = FakeMem({0x10000 - 0x4000: b"\0" * (0x4000 - 8) + struct.pack("<Q", 0xaaaa000010)})
        hits, off, n = L.tls_slot_scan(62, {1: dict(tls=0x10000)}, thds, mem)
        self.assertEqual((off, hits), (-8, {1: 0xaaaa000010}))

    def test_pthread_map_arm64(self):
        K = 0x7c0; tp1, tp2 = 0x100000, 0x200000
        def region(tp, lwp):
            b = bytearray(0x900); struct.pack_into("<i", b, 0x900 - K + 0xd0, lwp); return {tp - 0x900: bytes(b)}
        r = {}; r.update(region(tp1, 41)); r.update(region(tp2, 42))
        m, k, how = L.pthread_map(183, {41: dict(tls=tp1), 42: dict(tls=tp2)}, FakeMem(r))
        self.assertEqual(k, K); self.assertEqual(m, {tp1 - K: 41, tp2 - K: 42})
        m, k, how = L.pthread_map(62, {5: dict(tls=0x7f00)})
        self.assertEqual(m, {0x7f00: 5})


class TestArgv(unittest.TestCase):
    def test_argv_from_stack(self):
        base = 0x7ffd00000000; page = 4096
        strs = b"/usr/sbin/mysqld\0--password=x\0HOME=/root\0/usr/sbin/mysqld\0"
        s0 = base + 3 * page - len(strs) - 8
        a0, a1, e0, ex = s0, s0 + 17, s0 + 30, s0 + 41
        auxv = struct.pack("<QQQQQQ", 6, 4096, 31, ex, 0, 0)
        ptrs = struct.pack("<Q", 2) + struct.pack("<QQQ", a0, a1, 0) + struct.pack("<QQ", e0, 0) + auxv
        start = base + page
        mem = bytearray(3 * page)
        mem[start - base:start - base + len(ptrs)] = ptrs
        mem[s0 - base:s0 - base + len(strs)] = strs
        argv, envp = L.argv_from_stack(FakeMem({base: bytes(mem)}), ex, auxv)
        self.assertEqual(argv, ["/usr/sbin/mysqld", "--password=x"]); self.assertEqual(envp, ["HOME=/root"])
        self.assertEqual(L.argv_from_stack(FakeMem({}), ex, auxv), (None, None))


class TestMask(unittest.TestCase):
    def test_mask(self):
        self.assertEqual(L.mask("MYSQL_PWD", "abc"), "******** (set, 3 bytes)")
        self.assertEqual(L.mask("requirepass", "s3cret"), "******** (set, 6 bytes)")
        self.assertEqual(L.mask("HOME", "/root"), "/root")
        self.assertEqual(L.mask("api_key", ""), "")
        self.assertTrue(L.is_secret_key("AWS_SECRET_ACCESS_KEY")); self.assertFalse(L.is_secret_key("PATH"))

    def test_argv(self):
        out = L.mask_argv(["mysqld", "--password=abc", "--port=3306", "-pHunter2", "-p3306", "--requirepass", "zz", "--user=mysql",
                           "mysql://u:pw@h/db"])
        self.assertEqual(out[1], "--password=******** (set, 3 bytes)"); self.assertEqual(out[2], "--port=3306")
        self.assertEqual(out[3], "-p******** (set, 7 bytes)"); self.assertEqual(out[4], "-p3306")
        self.assertEqual(out[6], "******** (set, 2 bytes)"); self.assertEqual(out[7], "--user=mysql")
        self.assertEqual(out[8], "mysql://u:******** (set, 2 bytes)@h/db")

    def test_sql(self):
        s = L.mask_sql("CREATE USER 'a'@'%' IDENTIFIED BY 'hunter2'")
        self.assertNotIn("hunter2", s); self.assertIn("(set, 7 bytes)", s)
        s = L.mask_sql("CHANGE REPLICATION SOURCE TO SOURCE_HOST='h', SOURCE_PASSWORD='pw1'")
        self.assertNotIn("pw1", s)
        self.assertNotIn("abc", L.mask_sql("SET PASSWORD = 'abc'"))
        self.assertEqual(L.mask_sql("SELECT 1"), "SELECT 1")
        self.assertNotIn("xyz", L.mask_sql("AUTH xyz"))


class TestSecrets(unittest.TestCase):
    """spec 12: refs and the secrets line only in a run by the app (DBC_SECRETS)"""
    def tearDown(self):
        NS.pop("DBC_SECRETS", None); NS.pop("DBC_TEXT", None)

    def test_off_by_default(self):
        self.assertEqual(L.mask("MYSQL_PWD", "abc"), "******** (set, 3 bytes)")
        env = L.Env("t.none"); env.section_kv("x", [("pw", L.mask("password", "abc"))])
        buf = io.StringIO(); L.emit(env, buf)
        self.assertNotIn("DBCANVAS-SECRETS", buf.getvalue()); self.assertNotIn("abc", buf.getvalue())

    def test_refs_and_line(self):
        NS["DBC_SECRETS"] = 1
        a = L.mask("MYSQL_PWD", "hunter2")
        self.assertRegex(a, r"^\*{8} \(set, 7 bytes, ref s[0-9]+\)$")
        self.assertEqual(L.mask("MYSQL_PWD", "hunter2"), a)  # the same value keeps its ref
        s = L.mask_sql("CREATE USER 'a'@'%' IDENTIFIED BY 'zz9'")
        self.assertNotIn("zz9", s)
        env = L.Env("t.sec"); env.section_kv("x", [("pw", a), ("stmt", s)])
        buf = io.StringIO(); L.emit(env, buf)
        lines = buf.getvalue().splitlines()
        self.assertEqual(len(lines), 2)
        self.assertTrue(lines[0].startswith("<<DBCANVAS-SECRETS t.sec>> "))
        self.assertTrue(lines[1].startswith("<<DBCANVAS t.sec>> "))
        self.assertNotIn("hunter2", lines[1]); self.assertNotIn("zz9", lines[1])
        sec = json.loads(lines[0].split(">> ", 1)[1])
        vals = sorted(v["value"] for v in sec.values())
        self.assertEqual(vals, ["hunter2", "zz9"])
        self.assertEqual(sec[a.rsplit("ref ", 1)[1].rstrip(")")]["label"], "MYSQL_PWD")

    def test_text_report_has_none(self):
        NS["DBC_SECRETS"] = 1; NS["DBC_TEXT"] = 1
        self.assertEqual(L.mask("MYSQL_PWD", "abc"), "******** (set, 3 bytes)")


class TestBeside(unittest.TestCase):
    def test_fd_listing(self):
        t = "total 0\nlrwx------ 1 mysql mysql 64 Dec 19 10:20 11 -> /var/lib/mysql/#innodb_redo/#ib_redo182\n21 -> /var/lib/mysql/slow.log\n3 socket:[123]\n"
        m = L.parse_fd_listing(t)
        self.assertEqual(m[11], "/var/lib/mysql/#innodb_redo/#ib_redo182"); self.assertEqual(m[21], "/var/lib/mysql/slow.log")
        self.assertEqual(m[3], "socket:[123]")
        self.assertEqual(L.fd_kind("socket:[1]"), "socket"); self.assertEqual(L.fd_kind("/tmp/x (deleted)"), "deleted-file")

    def test_task_syscall(self):
        m = L.parse_task_syscall("25839 68 0xb 0xffff 0x600 0x5e200 0x0 0x0 0xffffe000 0xffffa000\n25840 running\n25841 -1 0x10 0x20\n")
        self.assertEqual(m[25839]["nr"], 68); self.assertEqual(m[25839]["args"][0], 11)
        self.assertTrue(m[25840]["running"]); self.assertEqual(m[25841]["nr"], -1)

    def test_section(self):
        t = "### ps -L\nx\n### /proc/PID/fd\n4 -> /a/binlog.index\n### next\n"
        self.assertEqual(L.parse_fd_listing(L._section(t, r"/proc/\S*/fd\b")), {4: "/a/binlog.index"})


    def test_writer_at(self):
        # B2: a live core's "now" is the writer's clock, from the core facts the analysis client wrote
        import tempfile
        with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as f:
            json.dump({"v": 1, "writer": {"writer": "dbcanvas-corewriter", "at": 1797908232.052}}, f)
        os.environ["DBC_CORE_FACTS"] = f.name
        try:
            self.assertEqual(L.writer_at(), 1797908232.052)
        finally:
            del os.environ["DBC_CORE_FACTS"]; os.unlink(f.name)
        self.assertIsNone(L.writer_at())

    def test_journal_killed_by(self):
        # V-8: Valkey 9.1.5 crash core, the journal beside it (test 2026-12-22)
        j = ("Dec 22 03:40:19 valkey-01 valkey-server[17377]: 17377:M 22 Dec 2026 03:40:19.605 # valkey 9.1.5 crashed by signal: 6, si_code: 0\n"
             "Dec 22 03:40:19 valkey-01 valkey-server[17377]: 17377:M 22 Dec 2026 03:40:19.605 # Killed by PID: 23141, UID: 0\n"
             "Dec 22 03:40:19 valkey-01 valkey-server[999]: 999:M 22 Dec 2026 03:40:19.605 # Killed by PID: 1, UID: 0\n")
        self.assertEqual(L.journal_killed_by(j, 17377)[:2], (23141, 0))
        self.assertEqual(L.journal_killed_by(j, 999)[:2], (1, 0))
        self.assertEqual(L.journal_killed_by("17377:M 22 Dec # Killed by PID: 5", 17377)[:2], (5, None))
        self.assertIsNone(L.journal_killed_by("nothing here", 1))

    def test_parse_taken_by(self):
        r = L.parse_taken_by("by=dbcanvas\nkind=abort\npid=18925\nsender=23897\nat=1797912512\n")
        self.assertEqual((r["by"], r["kind"], r["pid"], r["sender"]), ("dbcanvas", "abort", 18925, 23897))

    def test_taken_by_dbcanvas(self):
        # re-test PG 17.12 abort of backend 20451: the core says sender 22056 (the take's shell)
        tb = L.parse_taken_by("by=dbcanvas\nkind=abort\npid=20451\nsender=22056\nat=1797915180\n")
        self.assertTrue(L.taken_by_dbcanvas(tb, 20451, 22056))
        self.assertFalse(L.taken_by_dbcanvas(tb, 20451, 4242))
        self.assertFalse(L.taken_by_dbcanvas(tb, 20452, 22056))
        self.assertFalse(L.taken_by_dbcanvas(None, 20451, 22056))
        # the take saw the init-namespace pid that systemd-coredump names the file by
        sdc = "core.mysqld.500.0123456789abcdef0123456789abcdef.20451.1797927541000000"
        self.assertTrue(L.taken_by_dbcanvas(tb, 77, None, sdc))
        self.assertFalse(L.taken_by_dbcanvas(tb, 77, None, "core.mysqld.77"))
        self.assertTrue(L.taken_by_dbcanvas(tb, 20451, None))

    def test_systemd_core_time(self):
        # P-13: the collected copy's mtime was 17 s late; the name carries the crash time
        n = "core.postgres.26.4c1d5e0f8a9b4c2d9e7f6a5b4c3d2e1f.20779.1797909278000000"
        pid, t = L.systemd_core_time("/srv/x/" + n)
        self.assertEqual(pid, 20779)
        self.assertEqual(L.iso_ms(t), "2026-12-22T03:14:38.000Z")
        self.assertEqual(L.systemd_core_time(n + ".zst")[0], 20779)
        self.assertIsNone(L.systemd_core_time("core.valkey-server.17377.1797910727"))

    def test_systemd_core_upper_whole_seconds(self):
        # re-test Valkey crash core: the name's 1797915636000000 is whole seconds while the core's own
        # clocks say 05:00:36.262 (mstime) and .321 (blocked_last_cron): the upper bound is .636 + 1 s
        n = "core.valkey-server.991.0123456789abcdef0123456789abcdef.17351.1797915636000000.zst"
        t, whole = L.systemd_core_upper(n)
        self.assertTrue(whole)
        self.assertEqual(L.iso_ms(t), "2026-12-22T05:00:37.000Z")
        self.assertGreater(t, 1797915636.321)
        t, whole = L.systemd_core_upper(n.replace("1797915636000000", "1797915636412345"))
        self.assertFalse(whole)
        self.assertEqual(L.iso_ms(t), "2026-12-22T05:00:36.412Z")
        self.assertIsNone(L.systemd_core_upper("core.1234"))


class TestStacks(unittest.TestCase):
    def test_strip_args(self):
        ns = {}; exec(L._UNWIND_SRC.replace("import gdb, os", "import os"), ns)
        s = ns["_dbc_strip_args"]
        self.assertEqual(s("Log_file_handle::write(unsigned long, void const*)"), "Log_file_handle::write")
        self.assertEqual(s("std::function<void ()>::operator()() const"), "std::function<void ()>::operator()")
        self.assertEqual(s("log_writer"), "log_writer")
        self.assertEqual(s("Foo<int (*)(int)>::bar(int)"), "Foo<int (*)(int)>::bar")

    def test_state(self):
        fx = dict(name="futex", kind="futex")
        self.assertEqual(L.thread_state(["__lll_lock_wait", "pthread_mutex_lock", "x"], fx), "mutex")
        self.assertEqual(L.thread_state(["??", "pthread_cond_timedwait", "os_event::wait"], fx), "condition")
        self.assertEqual(L.thread_state(["??", "pthread_rwlock_rdlock"], fx), "rwlock")
        self.assertEqual(L.thread_state([], dict(name="fdatasync", kind="disk")), "fsync")
        self.assertEqual(L.thread_state([], dict(name="pwrite64", kind="disk")), "write")
        self.assertEqual(L.thread_state([], None), "running")
        self.assertEqual(L.top_own_frame([["read", "libc.so.6", 0], ["??", None, 0], ["my_read", None, 0]]), "my_read")

    def test_recover_fd_by_frame(self):
        fdm = dict(redo=dict(fd=11, path="./#innodb_redo/#ib_redo182"), paths={21: "/var/lib/mysql/slow.log"},
                   qlogs={"mysql_slow_log": 21}, fil_nodes=[dict(fd=27, name="temp_10.ibt", being_extended=1)])
        self.assertEqual(L.recover_fd_by_frame(["pwrite64", "Log_file_handle::write", "log_writer"], dict(name="pwrite64"), fdm)[0], 11)
        self.assertEqual(L.recover_fd_by_frame(["fallocate", "os_file_set_size", "fsp_try_extend_data_file"], dict(name="fallocate"), fdm)[0], 27)
        self.assertEqual(L.recover_fd_by_frame(["write", "my_write", "File_query_log::write_slow"], dict(name="write"), fdm)[0], 21)
        self.assertIsNone(L.recover_fd_by_frame(["write", "foo"], dict(name="write"), fdm)[0])

    def test_rw_state(self):
        self.assertEqual(L.rw_state(0x20000000), "not locked"); self.assertEqual(L.rw_state(0), "X-locked")
        self.assertEqual(L.rw_state(0x20000000 - 3), "S-locked by 3 reader(s)")
        self.assertTrue(L.rw_has_writer(0)); self.assertFalse(L.rw_has_writer(0x20000000 - 1))


class TestFrameEdges(unittest.TestCase):
    def test_redo_and_group_commit(self):
        # B3: the redo log writer stuck in pwrite64 is the root of log_write_up_to waiters and of
        # the group-commit leader, whose followers wait in enroll_for
        st = {34006: ["pwrite64", "os_file_io", "log_writer_write_buffer", "log_writer", "std::thread"],
              34141: ["__futex_abstimed_wait", "os_event::wait_time_low", "log_write_up_to", "innobase_flush_logs",
                      "MYSQL_BIN_LOG::process_flush_stage_queue", "MYSQL_BIN_LOG::ordered_commit"],
              34150: ["pthread_cond_wait", "Commit_stage_manager::enroll_for", "MYSQL_BIN_LOG::change_stage", "MYSQL_BIN_LOG::ordered_commit"],
              34151: ["pthread_cond_wait", "Commit_stage_manager::enroll_for", "MYSQL_BIN_LOG::change_stage", "MYSQL_BIN_LOG::ordered_commit"],
              34200: ["epoll_wait", "Mysqld_socket_listener::listen_for_connection_event"]}
        e = L.frame_edges(st)
        self.assertIn((34141, 34006, "condvar", "the redo log write up to its LSN (log_write_up_to): the log writer"), e)
        self.assertEqual(sorted((f, t) for f, t, k, o in e if k == "group commit"), [(34150, 34141), (34151, 34141)])
        self.assertFalse(any(f == 34200 for f, t, k, o in e))

    def test_redo_flush(self):
        # a commit that waits for its flush waits for the flusher in fdatasync, not for the writer,
        # which has nothing to write; also where the inlined log_wait_for_flush is not shown
        st = {28237: ["fdatasync", "os_file_fsync_posix", "os_file_flush_func", "Log_file_handle::fsync", "log_flush_low", "log_flusher"],
              28239: ["??", "pthread_cond_timedwait", "os_event::timed_wait", "os_event::wait_time_low", "Log_thread_waiting::wait", "log_writer"],
              28247: ["??", "pthread_cond_timedwait", "os_event::timed_wait", "os_event_wait_time_low", "log_wait_for_flush", "log_write_up_to", "dict_stats_thread"],
              29370: ["??", "pthread_cond_timedwait", "os_event::timed_wait", "log_write_up_to", "MYSQL_BIN_LOG::ordered_commit"]}
        e = L.frame_edges(st)
        self.assertEqual(sorted((f, t) for f, t, k, o in e), [(28247, 28237), (29370, 28237)])


class TestBase(unittest.TestCase):
    def test_iso_ms(self):
        self.assertEqual(L.iso_ms(1797676438.2890), "2026-12-19T10:33:58.289Z")
        self.assertEqual(L.iso_ms(1797676438.9996), "2026-12-19T10:33:59.000Z")

    def test_env_and_emit(self):
        e = L.Env("any.test")
        e.section_table("T", [("a", "A"), "b"], [{"a": 1, "b": 2}])
        e.section_kv("K", [("x", 1), ("y", None, "absent", "why not"), {"label": "z", "value": "v", "state": "inferred", "why": "rule"}])
        e.text("X", "hello")
        e.field("f", "read"); e.fact("signal", {"no": 6})
        e.node("thread:1", "thread", "LWP 1", lwp=1); e.node("obj:m", "object", "LOCK"); e.node("thread:2", "thread")
        e.edge("thread:1", "obj:m", "mutex", "m", None); e.edge("thread:1", "obj:m", "mutex", "dup", None)
        e.holds("thread:2", "obj:m", "owns"); e.time("upper", 1797676438.289, "src")
        with e.guard("step", "g"): raise ValueError("boom")
        d = e.to_dict()
        self.assertEqual(len(d["graph"]["edges"]), 2)
        self.assertEqual(d["fields"]["g"]["state"], "absent"); self.assertIn("step: boom", d["errors"])
        self.assertEqual(d["sections"][1]["items"][1]["state"], "absent")
        self.assertEqual(d["time"][0]["ts"], "2026-12-19T10:33:58.289Z")
        out = io.StringIO(); L.emit(e, out)
        line = out.getvalue()
        self.assertTrue(line.startswith("<<DBCANVAS any.test>> ")); self.assertEqual(line.count("\n"), 1)
        json.loads(line.split(">> ", 1)[1])
        # P-6/P-12: gdb's console turned the UTF-8 of "·" and "→" into octal (302267, 342206222);
        # the line is pure ASCII, non-ASCII text travels as \u escapes
        e2 = L.Env("any.test"); e2.node("backend:1", "backend", "pid 1", sub="idle in transaction \u00b7 Client:ClientRead")
        e2.text("fd 3 \u2192 file", "x"); out = io.StringIO(); L.emit(e2, out)
        self.assertTrue(all(ord(ch) < 128 for ch in out.getvalue()))
        d2 = json.loads(out.getvalue().split(">> ", 1)[1])
        self.assertEqual(d2["graph"]["nodes"][0]["sub"], "idle in transaction \u00b7 Client:ClientRead")
        self.assertEqual(d2["sections"][0]["title"], "fd 3 \u2192 file")
        sys.path.insert(0, HERE); import check_envelope
        self.assertEqual(check_envelope.validate(d), [])
        txt = L.render_text(d)
        self.assertIn("-- T", txt); self.assertIn("thread:1 --mutex--> obj:m", txt)

    def test_run_reader_survives(self):
        out = io.StringIO(); old = sys.stdout; sys.stdout = out
        try:
            L.run_reader("any.boom", lambda env: 1 / 0)
        finally:
            sys.stdout = old
        d = json.loads(out.getvalue().split(">> ", 1)[1])
        self.assertFalse(d["ok"]); self.assertIn("reader stopped", d["errors"][0])

    def test_mangled(self):
        self.assertIn("_ZL10fil_system", L.mangled_candidates("fil_system"))
        self.assertIn("_ZN4dblw1xE", L.mangled_candidates("dblw::x"))


def tiny_elf_with_symtab(syms, text_addr=0x1000):
    """64-bit ELF with .text (NOBITS), .symtab, .strtab, .shstrtab"""
    shstr = b"\0.text\0.symtab\0.strtab\0.shstrtab\0"
    strtab = b"\0"; ents = [b"\0" * 24]
    for name, val in syms:
        off = len(strtab); strtab += name.encode() + b"\0"
        ents.append(struct.pack("<IBBHQQ", off, 0x11, 0, 1, val, 8))
    symtab = b"".join(ents)
    body = symtab + strtab + shstr
    so = 64; st_off = so; str_off = so + len(symtab); sh_off_str = str_off + len(strtab); shoff = so + len(body)
    secs = [struct.pack("<IIQQQQIIQQ", 0, 0, 0, 0, 0, 0, 0, 0, 0, 0),
            struct.pack("<IIQQQQIIQQ", 1, 8, 6, text_addr, 0, 0x100, 0, 0, 16, 0),
            struct.pack("<IIQQQQIIQQ", 7, 2, 0, 0, st_off, len(symtab), 3, 1, 8, 24),
            struct.pack("<IIQQQQIIQQ", 15, 3, 0, 0, str_off, len(strtab), 0, 0, 1, 0),
            struct.pack("<IIQQQQIIQQ", 23, 3, 0, 0, sh_off_str, len(shstr), 0, 0, 1, 0)]
    eh = bytearray(64); eh[:4] = b"\x7fELF"; eh[4] = 2; eh[5] = 1
    struct.pack_into("<HH", eh, 0x10, 2, 62); struct.pack_into("<Q", eh, 0x28, shoff)
    struct.pack_into("<HHH", eh, 0x3A, 64, 5, 4)
    return bytes(eh) + body + b"".join(secs)


class TestSymtab(unittest.TestCase):
    def test_find_lto(self):
        f = io.BytesIO(tiny_elf_with_symtab([("_ZL10fil_system.lto_priv.0", 0x2040), ("other", 0x3000), ("page_cleaner_x", 1)]))
        hits, secs = L.symtab_find(f, L.mangled_candidates("fil_system"))
        self.assertEqual(hits, {"_ZL10fil_system.lto_priv.0": 0x2040})
        self.assertEqual([s for s in secs if s[0] == ".text"][0][2], 0x1000)
        hits, _ = L.symtab_find(f, L.mangled_candidates("page_cleaner"))
        self.assertEqual(hits, {})

    def test_tail_merged_strtab(self):
        # a symbol whose name is the tail of another string, and an overlapping candidate
        b = bytearray(tiny_elf_with_symtab([("_ZL10fil_system", 0x10), ("x", 0x20)]))
        # point symbol 2's st_name at the "fil_system" inside "_ZL10fil_system" (offset 1 + 5)
        symoff = 64 + 2 * 24
        struct.pack_into("<I", b, symoff, 1 + 5)
        hits, _ = L.symtab_find(io.BytesIO(bytes(b)), L.mangled_candidates("fil_system"))
        self.assertEqual(hits, {"_ZL10fil_system": 0x10, "fil_system": 0x20})


if __name__ == "__main__":
    unittest.main(verbosity=1)
