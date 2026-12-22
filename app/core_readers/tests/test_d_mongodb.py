# Unit tests of the mongodb readers' pure functions, with fixtures from the lab's out/ files
# (coredump-lab-2026-12-19/mongodb).
import json, os, re, shutil, struct, subprocess, sys, tempfile, types, unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import d_harness as H

OUT = os.path.join(H.LABS, "mongodb", "out")
L = H.load_reader("mongodb/locks.py")


def lab(name):
    p = os.path.join(OUT, name)
    if not os.path.exists(p):
        raise unittest.SkipTest("lab output %s not present" % p)
    return H.readf(p)


# a tiny BSON encoder for the fixtures
def e_str(s):
    b = s.encode() + b"\0"
    return struct.pack("<i", len(b)) + b


def e_doc(items, arr=False):
    body = b""
    for k, v in items:
        kb = str(k).encode() + b"\0"
        if isinstance(v, bool): body += b"\x08" + kb + (b"\x01" if v else b"\x00")
        elif isinstance(v, int) and -2 ** 31 <= v < 2 ** 31: body += b"\x10" + kb + struct.pack("<i", v)
        elif isinstance(v, int): body += b"\x12" + kb + struct.pack("<q", v)
        elif isinstance(v, float): body += b"\x01" + kb + struct.pack("<d", v)
        elif isinstance(v, str): body += b"\x02" + kb + e_str(v)
        elif v is None: body += b"\x0a" + kb
        elif isinstance(v, list): body += b"\x04" + kb + e_doc(list(enumerate(v)), True)
        elif isinstance(v, tuple) and v[0] == "uuid": body += b"\x05" + kb + struct.pack("<i", 16) + b"\x04" + v[1]
        else: body += b"\x03" + kb + e_doc(list(v.items()))
    return struct.pack("<i", len(body) + 5) + body + b"\0"


def frames_from_bt(txt):
    """'thread apply all bt' text -> [(lwp, [function names])]"""
    out = []
    for blk in re.split(r"\n(?=Thread \d+ \(Thread )", txt):
        m = re.match(r"Thread \d+ \(Thread 0x[0-9a-f]+ \(LWP (\d+)\)\):", blk)
        if not m: continue
        names = []
        for line in blk.splitlines()[1:]:
            fm = re.match(r"#\d+\s+(?:0x[0-9a-f]+ in )?(.*?) \(\)(?: from .*)?$", line)
            if fm: names.append(fm.group(1))
        out.append((int(m.group(1)), names))
    return out


class Mongo(unittest.TestCase):
    def test_bson_roundtrip_and_mask(self):
        doc = e_doc([("insert", "orders"), ("documents", [{"_id": 101, "w": 1}]), ("ordered", True),
                     ("lsid", {"id": ("uuid", bytes(range(16)))}), ("txnNumber", 2 ** 40), ("x", 1.5), ("n", None),
                     ("security", {"keyFile": "/etc/mongo.keyFile", "password": "s3cret"})])
        d = L.bson_doc(doc)
        self.assertEqual(d["insert"], "orders")
        self.assertEqual(d["documents"], [{"_id": 101, "w": 1}])
        self.assertEqual(d["lsid"]["id"], {"$uuid": bytes(range(16)).hex()})
        self.assertEqual(d["txnNumber"], 2 ** 40)
        m = L.mask_bson(d)
        self.assertEqual(m["security"], {"keyFile": "******** (set, 18 bytes)", "password": "******** (set, 6 bytes)"})
        self.assertEqual(m["insert"], "orders")
        self.assertIn("(", L.js({"a": "x" * 2000}, 50))

    def test_mask_log_line(self):
        s = '{"attr":{"user":"bob","pwd":"x","keyFile":"/etc/k"}}'
        self.assertEqual(L.mask_log_line(s), '{"attr":{"user":"bob","pwd":"******** (set, 1 bytes)","keyFile":"******** (set, 6 bytes)"}}')
        u = '{"attr":{"uri":"mongodb://app:s3cr3t@rs0.example:27017/?replicaSet=rs0"}}'
        self.assertEqual(L.mask_log_line(u), '{"attr":{"uri":"mongodb://app:******** (set, 6 bytes)@rs0.example:27017/?replicaSet=rs0"}}')

    def test_mask_commands_and_uris(self):
        m = L.mask_bson({"createUser": "bob", "pwd": "hunter2", "roles": ["readWrite"], "$db": "admin"})
        self.assertEqual(m, {"createUser": "bob", "pwd": "******** (set, 7 bytes)", "roles": ["readWrite"], "$db": "admin"})
        m = L.mask_bson({"saslContinue": 1, "conversationId": 1, "payload": {"$binary": "c2VjcmV0", "subType": 0, "len": 6}})
        self.assertEqual(m["payload"], {"$binary": "******** (set, 8 bytes)", "subType": 0, "len": 6})
        m = L.mask_bson({"net": {"port": 27017}, "replication": {"uri": "mongodb://u:pw@h/"}})
        self.assertEqual(m["replication"]["uri"], "mongodb://u:******** (set, 2 bytes)@h/")
        self.assertEqual(m["net"], {"port": 27017})

    def test_mask_refs_in_a_run_by_the_app(self):
        """DBC_SECRETS=1 (the app's run): masked values name refs, labelled by command and field"""
        L.DBC_SECRETS = 1
        L.__dict__.pop("_DBC_SECRETS_LOCAL", None)
        try:
            out = [L.mask_bson({"createUser": "bob", "pwd": "hunter2"}),
                   L.mask_bson({"config": "/etc/mongod.conf", "security": {"keyFile": "/etc/mongo.key"}}),
                   L.mask_log_line('{"attr":{"pwd":"logpw","uri":"mongodb://a:uripw@h/"}}')]
            text = json.dumps(out)
            for secret in ("hunter2", "/etc/mongo.key", "logpw", "uripw"):
                self.assertNotIn(secret, text)
            self.assertRegex(out[0]["pwd"], r"^\*{8} \(set, 7 bytes, ref s[0-9]+\)$")
            vals = json.loads(L.dbc_secrets_line("mongodb.ops", text).split(">> ", 1)[1])
            by_label = dict((v["label"], v["value"]) for v in vals.values())
            self.assertEqual(by_label["createUser pwd"], "hunter2")
            self.assertEqual(by_label["security.keyFile"], "/etc/mongo.key")
            self.assertEqual(by_label["log pwd"], "logpw")
            self.assertEqual(by_label["connection string password"], "uripw")
        finally:
            del L.DBC_SECRETS
            L.__dict__.pop("_DBC_SECRETS_LOCAL", None)
        self.assertNotIn("ref s", L.mask_bson({"createUser": "b", "pwd": "x"})["pwd"])

    def test_mask_bare_common(self):
        """mongodb/_common.py loaded on its own (no _lib): still masked, without a length"""
        B = types.ModuleType("mongodb_common_bare")
        exec(compile(H.readf(os.path.join(H.ROOT, "mongodb", "_common.py")), "mongodb/_common.py", "exec"), B.__dict__)
        self.assertNotIn("masked", B.__dict__)
        self.assertEqual(B.mask_bson({"security": {"keyFile": "/k", "password": "s"}}), {"security": {"keyFile": "<masked>", "password": "<masked>"}})
        self.assertEqual(B.mask_log_line('{"pwd":"x","u":"mongodb://a:b@h"}'), '{"pwd":"<masked>","u":"mongodb://a:<masked>@h"}')

    def test_nss(self):
        raw = bytearray(24); b = bytes([3]) + b"lab.orders"; raw[:len(b)] = b; raw[23] = (len(b) << 2) | 2
        self.assertEqual(L.nss_bytes(bytes(raw)), "lab.orders")
        heap = {0x5000: bytes([3]) + b"lab.$cmd"}
        raw2 = struct.pack("<QQ", 0x5000, 9) + b"\0" * 8
        self.assertEqual(L.nss_bytes(raw2, lambda a, n: heap[a][:n]), "lab.$cmd")
        tenant = bytes([3 | 0x80]) + b"T" * 12 + b"lab.x"
        raw3 = bytearray(24); raw3[:len(tenant)] = tenant; raw3[23] = (len(tenant) << 2) | 2
        self.assertEqual(L.nss_bytes(bytes(raw3)), "lab.x")

    def test_lock_graph_from_lab(self):
        txt = lab("02-locks.txt")
        heads = {}; cur = None
        for line in txt.splitlines():
            m = re.match(r"RESOURCE (\S+)", line)
            if m: cur = m.group(1); heads[cur] = {"granted": [], "pending": []}; continue
            m = re.match(r"\s+(GRANTED|PENDING) (\S+)\s+\S+\s+(?:\S+\s+)?locker#(\d+)", line)
            if m and cur:
                heads[cur]["granted" if m.group(1) == "GRANTED" else "pending"].append((int(m.group(3)), L.LOCKMODE.index(m.group(2))))
        coll = [h for h, d in heads.items() if d["pending"]]
        self.assertEqual(len(coll), 1)
        edges = L.lock_edges(heads)
        # collMod (10363) wants X behind the idle transaction's IX (10275); each insert waits on the pending X ahead
        self.assertIn((10363, coll[0], 10275, "X", "IX"), edges)
        for ins in (10459, 10468, 10477):
            self.assertIn((ins, coll[0], 10363, "IX", "X (pending ahead)"), edges)
            self.assertNotIn((ins, coll[0], 10275, "IX", "IX"), edges)       # IX is compatible with IX
        self.assertEqual(L.lock_roots(edges), [10275])
        self.assertEqual(L.lsid_from_debuginfo("lsid: 442253d2-cf18-432c-bef8-9f19c73928db, u4nTF1+w=, (None)"), "442253d2-cf18-432c-bef8-9f19c73928db")
        self.assertEqual(L.resid_h((4 << 60) | 891678894050290732), "COLLECTION:891678894050290732")

    def test_ops_ticks(self):
        O = H.load_reader("mongodb/ops.py")
        self.assertEqual(O.secs_from_ticks(96233893630346, 96233893630346 - 963 * 10 ** 9), 963.0)
        self.assertIsNone(O.secs_from_ticks(5, 0))

    def test_repl_self_row(self):
        # bug 7: the node's own row read UNKNOWN / health -1 (truth PRIMARY / 1)
        R = H.load_reader("mongodb/repl.py")
        self.assertEqual(R.member_state(True, True, 6, "PRIMARY", -1), ("PRIMARY (self)", 1))
        self.assertEqual(R.member_state(False, True, 2, "PRIMARY", 1), ("SECONDARY", 1))

    def test_locks_collection_from_the_command(self):
        # re-test PSMDB 8.0.40: the collMod waiter's CurOp namespace is lab.$cmd; truth lab.orders
        L = H.load_reader("mongodb/locks.py")
        self.assertEqual(L.op_namespace("lab.$cmd", {"collMod": "orders", "validator": {}}), "lab.orders")
        self.assertEqual(L.op_namespace("lab.orders", {"insert": "orders"}), "lab.orders")
        self.assertEqual(L.op_namespace("lab.$cmd", {"ping": 1}), "lab.$cmd")
        self.assertEqual(L.op_namespace("admin.$cmd", {"renameCollection": "lab.a", "to": "lab.b"}), "lab.a")
        # the waiters in lockInfo order: collMod X first, then the three inserts
        self.assertEqual(L.collection_name(["lab.$cmd", "lab.orders", "lab.orders", None]), "lab.orders")
        self.assertIsNone(L.collection_name(["lab.$cmd", None]))

    def test_config_reads_a_vector_of_strings_with_gdb(self):
        # re-test: bind_ips (std::vector<std::string>, truth "*") was absent: its type name matched the
        # std::string case, and vec() sized the elements by the typedef'd pointer (8 bytes)
        if not (shutil.which("gdb") and shutil.which("g++")): self.skipTest("no gdb or g++")
        d = tempfile.mkdtemp()
        try:
            with open(os.path.join(d, "v.cpp"), "w") as f:
                f.write('#include <vector>\n#include <string>\nstd::vector<std::string> bind_ips;\nstd::string one = "x";\n'
                        'int main(){ bind_ips.push_back("*"); bind_ips.push_back("127.0.0.1"); __builtin_trap(); }\n')
            subprocess.check_call(["g++", "-g", "-O0", "-o", os.path.join(d, "v"), os.path.join(d, "v.cpp")])
            with open(os.path.join(d, "t.py"), "w") as f:
                f.write("import sys\nsys.path.insert(0, %r)\nimport d_harness as H\nC = H.load_reader('mongodb/config.py')\n"
                        "print('VEC=' + C.simple(gdb.parse_and_eval('bind_ips')))\nprint('STR=' + C.simple(gdb.parse_and_eval('one')))\n"
                        % os.path.dirname(os.path.abspath(__file__)))
            out = subprocess.run(["gdb", "-q", "-batch", "-nx", "-ex", "run", "-x", os.path.join(d, "t.py"), os.path.join(d, "v")],
                                 capture_output=True, text=True, timeout=120).stdout
            if "VEC=" not in out: self.skipTest("gdb could not run the program here: " + out[-200:])
            self.assertIn("VEC=*, 127.0.0.1", out)
            self.assertIn("STR=x", out)
        finally:
            shutil.rmtree(d, ignore_errors=True)

    def test_repl_standalone(self):
        # re-test N-9: a standalone read STARTUP / term -1 / self index -1 / replica set ""
        R = H.load_reader("mongodb/repl.py")
        self.assertTrue(R.is_standalone("", -1))
        self.assertFalse(R.is_standalone("psmrs-cluster-01", 0))
        self.assertFalse(R.is_standalone(None, -1))      # not readable: decides nothing

    def test_no_types_points_to_read_with_types(self):
        # re-test N-10: the off reason was "build a thin debug file … with _tools/mongodb-thin-debuginfo.py"
        for rel in ("mongodb/locks.py", "mongodb/ops.py"):
            M = H.load_reader(rel)
            self.assertIn("Read with types", M.NO_TYPES)
            self.assertNotIn("_tools/", M.NO_TYPES)

    def test_config_fcv_text(self):
        C2 = H.load_reader("mongodb/config.py")
        self.assertEqual(C2.fcv_text("kVersion_8_0"), "8.0")            # truth getParameter: 8.0
        self.assertEqual(C2.fcv_text("kUpgradingFrom_7_0_To_8_0"), "upgrading from 7.0 to 8.0")
        self.assertEqual(C2.fcv_text("kInvalid"), "kInvalid")

    def test_config_checked_str(self):
        C2 = H.load_reader("mongodb/config.py")
        with self.assertRaises(Exception):
            C2.checked_str("<str? There is no member or method named _M_string_length.>")
        self.assertEqual(C2.checked_str("127.0.0.1"), "127.0.0.1")

    def test_wt_timestamp(self):
        W = H.load_reader("mongodb/wiredtiger.py")
        self.assertEqual(W.wt_ts_text("stable_timestamp", 7721966880239386625), "(1797910519,1) 2026-12-22T03:35:19Z")
        self.assertEqual(W.wt_ts_text("oldest_id", 398), 398)

    def test_repl_behind(self):
        R = H.load_reader("mongodb/repl.py")
        txt = lab("03-repl.txt")
        mem = []
        for m in re.finditer(r"^(\S+:\d+)\s+\d+\s+\S+.*appliedWall=(\S+)", txt, re.M):
            import datetime
            t = datetime.datetime.strptime(m.group(2), "%Y-%m-%dT%H:%M:%S.%fZ").replace(tzinfo=datetime.timezone.utc).timestamp()
            mem.append({"host": m.group(1), "self": m.group(1).startswith("psmrs-1"), "applied_wall_ms": int(round(t * 1000))})
        selfwall = [m["applied_wall_ms"] for m in mem if m["self"]][0]
        self.assertEqual(R.behind(mem, selfwall), [("psmrs-2.example.net:27017", 970.8), ("psmrs-3.example.net:27017", 970.8)])

    def test_ramlog_and_version(self):
        G = H.load_reader("mongodb/log.py")
        self.assertEqual(G.ring_order(1, 4, 1024), [1, 2, 3])
        self.assertEqual(len(G.ring_order(5, 4, 1024)), 1023)        # full ring, as in the lab (1023 kept of 1024)
        line = '{"t":{"$date":"2026-12-19T09:40:00.000+00:00"},"s":"I","c":"CONTROL","id":23403,"ctx":"initandlisten","msg":"Build Info","attr":{"buildInfo":{"version":"8.0.40-17","gitVersion":"abc"}}}'
        self.assertEqual(G.version_from_log(["x", line]), "8.0.40-17")
        self.assertIsNone(G.version_from_log(lab("05-ramlog.txt").splitlines()))   # rotated out in the lab's ring

    def test_wt_sum_slots(self):
        W = H.load_reader("mongodb/wiredtiger.py")
        self.assertEqual(W.sum_slots([struct.pack("<3q", 1, 2, 3), struct.pack("<3q", 10, -2, 0)], 3), [11, 0, 3])

    def test_absl_full_slots(self):
        self.assertEqual(L.absl_full_slots(bytes([0x80, 0x12, 0xfe, 0x00, 0xff])), [1, 3])

    def test_hang_classify(self):
        G = H.load_reader("mongodb/hang.py")
        mutex = {0x1008: struct.pack("<i", 1805)}
        w, k, o = G.classify("futex", ["__lll_lock_wait", "pthread_mutex_lock"], 0x1000, 128, lambda a, n: mutex[a])
        self.assertEqual((k, o), ("mutex", 1805))
        self.assertEqual(G.classify("futex", ["__futex_abstimed_wait_cancelable64", "pthread_cond_wait@@GLIBC_2.17"], 0x10, 0)[1], "condvar")
        self.assertEqual(G.classify("fdatasync", [], 12, 0)[:2], ("fdatasync fd=12", "disk"))
        self.assertEqual(G.classify("recvmsg", [], 7, 0)[1], "network")
        self.assertEqual(G.classify("ppoll", [], 0x2000, 1, lambda a, n: struct.pack("<ihh", 33, 1, 0))[0], "ppoll fds=[33]")

    def test_hang_groups_symbols_only(self):
        G = H.load_reader("mongodb/hang.py")
        threads = frames_from_bt(lab("symbols-only-bt-all.txt"))
        self.assertEqual(len(threads), 287)
        top = {"__futex_abstimed_wait_cancelable64": "futex", "recvmsg": "recvmsg", "poll": "ppoll", "epoll_pwait": "epoll_pwait",
               "sigtimedwait": "rt_sigtimedwait", "clock_nanosleep@@GLIBC_2.17": "clock_nanosleep"}
        per = []
        for lwp, names in threads:
            sysname = top.get(names[0] if names else "", "?")
            w, k, o = G.classify(sysname, names, 0, 0)
            per.append({"lwp": lwp, "wait": w, "keys": G.key_frames(names)})
        groups = G.group_threads(per)
        self.assertEqual(sum(c for c, w, k, l in groups), 287)
        self.assertEqual(groups[0][0], 135)                      # idle connections reading their next command (lab: 135)
        self.assertIn("CommonAsioSession", groups[0][2])     # symbols only: no inlined frames, so not readFromStream
        self.assertLess(len(groups), 60)


    def test_hang_frame_waits_symbols_only(self):
        # MongoDB test 2026-12-22 bug 2: lock-manager and write-concern waiters seen in the frames
        G = H.load_reader("mongodb/hang.py")
        threads = frames_from_bt(lab("symbols-only-bt-all.txt"))
        got = {}
        for lwp, names in threads:
            k = G.frame_wait(names, "futex")
            if k: got[k] = got.get(k, 0) + 1
        self.assertEqual(got, {"lock": 4, "write concern": 2})
        self.assertIsNone(G.frame_wait(["mongo::Locker::_lockComplete"], "other"))   # running, not waiting

    def test_stack_bytes_stops_at_the_mapping_end(self):
        # bug 9: a read crossing the end of the stack mapping must not lose the stack
        G = H.load_reader("mongodb/hang.py")
        top = 0x10000 + 3 * 4096
        def read(a, n):
            if a + n > top: raise IOError("past the end")
            return b"\x01" * n
        b = G.stack_bytes(read, 0x10000 + 100)
        self.assertEqual(len(b), top - (0x10000 + 100))


if __name__ == "__main__":
    unittest.main()
