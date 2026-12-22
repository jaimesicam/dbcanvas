# Unit tests of the valkey readers' pure functions, with fixtures from the lab's out/ files
# (coredump-lab-2026-12-19/valkey). Memory-reading helpers run against a fake memory.
import json, os, re, struct, sys, types, unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import d_harness as H

OUT = os.path.join(H.LABS, "valkey", "out")
C = H.load_reader("valkey/clients.py")


def lab(name):
    p = os.path.join(OUT, name)
    if not os.path.exists(p):
        raise unittest.SkipTest("lab output %s not present" % p)
    return H.readf(p)


class FakeMem(object):
    def __init__(self): self.m = {}
    def put(self, a, b):
        for i, x in enumerate(b): self.m[a + i] = x
    def __call__(self, a, n):
        try: return bytes(self.m[a + i] for i in range(n))
        except KeyError: return None


class Valkey(unittest.TestCase):
    def tearDown(self):
        C._MEM = None

    def test_mask_argv(self):
        M = "******** (set, %d bytes)"
        self.assertEqual(C.vk_mask_argv(["AUTH", "user", "pw"]), ["AUTH", M % 4, M % 2])
        self.assertEqual(C.vk_mask_argv(["HELLO", "3", "AUTH", "default", "pw"]), ["HELLO", "3", "AUTH", M % 7, M % 2])
        self.assertEqual(C.vk_mask_argv(["MIGRATE", "h", "6379", "", "0", "5000", "AUTH", "pw", "KEYS", "k"]),
                         ["MIGRATE", "h", "6379", "", "0", "5000", "AUTH", M % 2, "KEYS", "k"])
        self.assertEqual(C.vk_mask_argv(["MIGRATE", "h", "6379", "", "0", "5000", "AUTH2", "u", "pw", "KEYS", "k"]),
                         ["MIGRATE", "h", "6379", "", "0", "5000", "AUTH2", "u", M % 2, "KEYS", "k"])
        self.assertEqual(C.vk_mask_argv(["ACL", "SETUSER", "bob", "on", ">secret", "#abc", "~*"]),
                         ["ACL", "SETUSER", "bob", "on", ">" + M % 6, "#" + M % 3, "~*"])
        self.assertEqual(C.vk_mask_argv(["CONFIG", "SET", "requirepass", "x", "maxmemory", "1gb"]), ["CONFIG", "SET", "requirepass", M % 1, "maxmemory", "1gb"])
        self.assertEqual(C.vk_mask_argv(["EVAL", "local n=0 while true do n=n+1 end", "1", "{bar}k1"]), ["EVAL", "local n=0 while true do n=n+1 end", "1", "{bar}k1"])
        raw = "*2\r\n$4\r\nAUTH\r\n$2\r\npw\r\n"
        self.assertTrue(C.mask_raw(raw).startswith("[hidden"))
        self.assertNotIn("pw\r", C.mask_raw(raw))
        self.assertTrue(C.mask_raw(raw).endswith(M % len(raw)))
        self.assertEqual(C.mask_raw("*1\r\n$4\r\nPING\r\n"), "*1\r\n$4\r\nPING\r\n")
        self.assertEqual(C.mask_val("abcd"), M % 4)
        self.assertEqual(C.mask_val(""), "(empty)")

    def test_mask_refs_in_a_run_by_the_app(self):
        """DBC_SECRETS=1 (the app's run): every masked value names a ref, and the secrets line holds
        the value under a meaningful label; the envelope text itself never does"""
        C.DBC_SECRETS = 1
        C.__dict__.pop("_DBC_SECRETS_LOCAL", None)
        try:
            out = C.vk_mask_argv(["AUTH", "default", "hunter2"]) + C.vk_mask_argv(["HELLO", "3", "AUTH", "bob", "pa55"]) + \
                C.vk_mask_argv(["ACL", "SETUSER", "bob", ">topsecret"]) + C.vk_mask_argv(["CONFIG", "SET", "masterauth", "mpw"]) + \
                [C.mask_val("rpw123", "config requirepass"), C.mask_raw("*2\r\n$4\r\nAUTH\r\n$3\r\nxyz\r\n", "query buffer head")]
            text = json.dumps(out)
            for secret in ("hunter2", "pa55", "topsecret", "mpw", "rpw123", "xyz"):
                self.assertNotIn(secret, text)
            self.assertRegex(out[2], r"^\*{8} \(set, 7 bytes, ref s[0-9]+\)$")
            self.assertRegex(out[-2], r"^\*{8} \(set, 6 bytes, ref s[0-9]+\)$")
            line = C.dbc_secrets_line("valkey.clients", text)
            vals = json.loads(line.split(">> ", 1)[1])
            by_label = dict((v["label"], v["value"]) for v in vals.values())
            self.assertEqual(by_label["AUTH argument"], "hunter2")
            self.assertEqual(by_label["HELLO AUTH password"], "pa55")
            self.assertEqual(by_label["ACL SETUSER password"], "topsecret")
            self.assertEqual(by_label["CONFIG SET masterauth"], "mpw")
            self.assertEqual(by_label["config requirepass"], "rpw123")
            self.assertIn("xyz", by_label["query buffer head"])
        finally:
            del C.DBC_SECRETS
            C.__dict__.pop("_DBC_SECRETS_LOCAL", None)
        self.assertNotIn("ref s", C.vk_mask_argv(["AUTH", "x"])[1])

    def test_mask_bare_common(self):
        """valkey/_common.py loaded on its own (no _lib): still masked, without a length"""
        B = types.ModuleType("valkey_common_bare")
        exec(compile(H.readf(os.path.join(H.ROOT, "valkey", "_common.py")), "valkey/_common.py", "exec"), B.__dict__)
        self.assertNotIn("masked", B.__dict__)
        self.assertEqual(B.vk_mask_argv(["AUTH", "user", "pw"]), ["AUTH", "********", "********"])
        self.assertEqual(B.vk_mask_argv(["ACL", "SETUSER", "bob", ">secret"]), ["ACL", "SETUSER", "bob", ">********"])
        self.assertEqual(B.vk_mask_argv(["CONFIG", "SET", "requirepass", "x"]), ["CONFIG", "SET", "requirepass", "********"])
        self.assertEqual(B.mask_raw("*2\r\n$4\r\nAUTH\r\n"), "[hidden: buffer contains AUTH/HELLO/pass]")
        self.assertEqual(B.mask_val("abcd"), "******** (set, 4 bytes)")

    def test_flags_text_matches_client_list(self):
        seen = set(re.findall(r"flags=([A-Za-z]+)", lab("truth-client-list.txt")))
        cases = {"N": {}, "b": {"blocked": True}, "x": {"multi": True}, "P": {"pubsub": True}, "S": {"replica": True},
                 "tB": {"tracking": True, "tracking_bcast": True}}
        for want, f in cases.items():
            self.assertIn(want, seen)
            self.assertEqual(C.flags_text(f), want)

    def test_sds(self):
        fm = FakeMem(); C._MEM = fm
        s = b"value-1"
        fm.put(0x1000, bytes([len(s) << 3 | 0]) + s + b"\0")            # SDS_TYPE_5
        self.assertEqual(C.sdslen(0x1001), 7); self.assertEqual(C.sds(0x1001), "value-1")
        fm.put(0x2000, bytes([7, 7, 1]) + s + b"\0")                    # SDS_TYPE_8: len, alloc, flags
        self.assertEqual(C.sdslen(0x2003), 7); self.assertEqual(C.sds(0x2003, 3), "val...(7 bytes)")

    def test_rax(self):
        fm = FakeMem(); C._MEM = fm
        # head: compressed node "ERR" (not a key) -> child: key node, size 0, value pointer
        hdr = lambda iskey, isnull, iscompr, size: struct.pack("<I", iskey | isnull << 1 | iscompr << 2 | size << 3)
        fm.put(0x100, hdr(0, 0, 1, 3) + b"ERR" + b"\0" + struct.pack("<Q", 0x200))   # 4+3, pad 1 -> child at +8
        fm.put(0x200, hdr(1, 0, 0, 0) + b"\0" * 4 + struct.pack("<Q", 0x300))        # size 0: pad 4, value ptr
        self.assertEqual(list(C.rax_iter(0x100)), [(b"ERR", 0x300)])

    def test_client_age_at_core_time(self):
        # re-test V4-3: a busy script froze cmd_time_snapshot 13 s before the core; unixtime moved on
        snap, now_ms, now_s = 1797000000000, 1797000013400, 1797000013
        now = C.core_now_s(now_s, now_ms, snap)
        self.assertEqual(now, 1797000013)
        self.assertEqual(C.age_idle(now, 1797000000 - 2, 1797000000 - 2), (15, 15))
        self.assertEqual(C.age_idle(now, 1797000013, 0), (0, None))
        age, idle = C.age_idle(now, 1797000010, 1797000005)   # never idle longer than connected
        self.assertLessEqual(idle, age)
        self.assertEqual(C.core_now_s(0, 0, None), 0)

    def test_slot_ranges(self):
        bm = bytearray(2048)
        for i in list(range(0, 5461)) + [6000]: bm[i >> 3] |= 1 << (i & 7)
        self.assertEqual(C.slot_ranges(bytes(bm)), "0-5460 6000")
        self.assertIn("10923-16383", lab("04-cluster.txt"))
        bm = bytearray(2048)
        for i in range(10923, 16384): bm[i >> 3] |= 1 << (i & 7)
        self.assertEqual(C.slot_ranges(bytes(bm)), "10923-16383")

    def test_version_candidates(self):
        ro = b"\0valkey_version:%s\0" + b"\x009.1.5\x00" + b"\x007.2.4\x00" + b"\x00Lua 5.1.5\x00"
        self.assertEqual(C.version_candidates(ro), ["9.1.5", "7.2.4"])

    def test_hang_graph_from_lab(self):
        G = H.load_reader("valkey/hang.py")
        txt = lab("09-hang.txt")
        main = {"lwp": 256, "frames": re.search(r"== main thread LWP 256\n\s+(.*)", txt).group(1).split(" <- ")}
        exe = {"id": 708, "name": "busyscript", "argv": "EVAL local n=0 while true do n=n+1 end 1 {bar}k1", "for_s": 9.1,
               "script": "6f82ea19981a55c7095d57912855690bcd27093e", "timedout": True}
        clients = []
        for m in re.finditer(r"client id=(\d+) (\S+) -> (.*)", txt):
            cid, name, why = int(m.group(1)), m.group(2), m.group(3)
            c = {"id": cid, "name": name, "addr": "10.0.0.%d:1" % (cid % 250), "unsent": 0, "unprocessed": 0}
            b = re.match(r"blocked (\w+) on (.*)", why)
            if b and b.group(1) != "wait":
                c["blocked"] = {"type": b.group(1), "keys": re.findall(r"'([^']+)'", b.group(2)), "timeout_s": None}
            elif b:
                w = re.search(r"needs (\d+) replica ACKs at offset (\d+)", why)
                c["blocked"] = {"type": "wait", "keys": [], "numreplicas": int(w.group(1)), "reploffset": int(w.group(2))}
            o = re.search(r"output not drained: (\d+) bytes", why)
            if o: c["unsent"] = int(o.group(1))
            clients.append(c)
        clients.append({"id": 709, "name": "behind", "unprocessed": 31, "unsent": 0})
        nodes, edges, root = G.hang_graph(main, exe, clients, 1)
        self.assertIn("client id 708 (busyscript)", root)
        self.assertIn("TIMED OUT", root)
        e = dict(((f, t), (k, o)) for f, t, k, o, s in edges)
        self.assertEqual(e[("client:709", "client:708")][0], "client")
        # V-4: the busy script is the root of everything that waits (blocked keys, replica ACKs, input)
        self.assertEqual(e[("obj:keys {bar}q2, {bar}q1", "client:708")][0], "client")
        self.assertEqual(e[("obj:replica acks at offset 701491", "client:708")][0], "client")
        self.assertTrue(all(s == 9.1 for f, t, k, o, s in edges if t == "client:708"))
        self.assertEqual(e[("client:670", "obj:replica acks at offset 701491")][0], "replication")
        self.assertEqual(e[("client:690", "peer:10.0.0.190:1")][0], "network")
        self.assertIn(("client:664", "obj:keys {bar}q2, {bar}q1"), e)
        self.assertEqual(sum(1 for f, t, k, o, s in edges if k == "lock" and t.startswith("obj:keys")), 7)
        n = dict((i, x) for i, k, l, x in nodes)
        self.assertEqual(n["client:708"]["lwp"], 256)
        self.assertIn("never satisfied", n["obj:replica acks at offset 701491"]["why"])
        self.assertEqual(G.thread_kind(["__futex_abstimed_wait_cancelable64", "pthread_cond_wait@@GLIBC_2.17", "bioProcessBackgroundJobs"]), "bio worker (idle on its condvar)")
        self.assertEqual(G.thread_kind(["background_thread_sleep", "background_work"]), "jemalloc background thread")

    def test_hang_graph_idle(self):
        G = H.load_reader("valkey/hang.py")
        nodes, edges, root = G.hang_graph({"lwp": 5, "frames": ["epoll_pwait", "aeApiPoll.lto_priv.0", "aeMain"]}, None, [{"id": 1, "unprocessed": 10}], 0)
        self.assertIn("idle", root)
        self.assertEqual(edges, [])         # input waits behind a busy loop only

    def test_hang_graph_short_command_is_not_a_root(self):
        G = H.load_reader("valkey/hang.py")
        exe = {"id": 3, "name": "", "argv": "GET k", "for_s": 0.0}
        nodes, edges, root = G.hang_graph({"lwp": 5, "frames": ["call"]}, exe,
                                          [{"id": 1, "blocked": {"type": "list", "keys": ["q"], "timeout_s": None}}], 0)
        self.assertEqual([(f, t) for f, t, k, o, s in edges], [("client:1", "obj:keys q")])

    def test_used_memory_signed(self):
        # re-test 9.1.5: one per-thread counter below zero made the unsigned sum 2^64 + 37,113,456
        # (truth used_memory 36,923,976, 13 s before the core)
        I = H.load_reader("valkey/info.py")
        words = [0] * 7 + [37500000, (1 << 64) - 386544, 0, 0] + [0] * 21
        self.assertEqual(I.zmalloc_used_sum(words), 37113456)
        self.assertEqual(sum(words), (1 << 64) + 37113456)
        self.assertLess(abs(I.zmalloc_used_sum(words) - 36923976), 1 << 20)

    def test_hang_graph_lists_client_answered_busy(self):
        # re-test 9.1.5: 'behind' sent SET 5 s into the busy EVAL (started 05:00:09) and got -BUSY: not
        # queued, nothing unprocessed, but behind the script; the executing client is running
        G = H.load_reader("valkey/hang.py")
        snap = 1797915609123
        self.assertTrue(G.busy_answered(1797915614, snap))
        self.assertFalse(G.busy_answered(1797915609, snap))
        self.assertFalse(G.busy_answered(None, snap))
        exe = {"id": 64, "name": "busyscript", "argv": "EVAL local n=0 while true do n=n+1 end 1 {bar}k1", "for_s": 13.0,
               "script": "6f82ea19", "timedout": True}
        clients = [{"id": 70, "name": "behind", "unprocessed": 0, "unsent": 0, "busy_answered": True, "lastcmd": "set"},
                   {"id": 12, "name": "idle1", "unprocessed": 0, "unsent": 0, "busy_answered": False}]
        nodes, edges, root = G.hang_graph({"lwp": 17351, "frames": ["luaV_execute"]}, exe, clients, 1)
        e = dict(((f, t), (k, o)) for f, t, k, o, s in edges)
        self.assertIn(("client:70", "client:64"), e)
        self.assertIn("SET answered -BUSY", e[("client:70", "client:64")][1])
        self.assertNotIn(("client:12", "client:64"), e)
        n = dict((i, x) for i, k, l, x in nodes)
        self.assertEqual(n["client:64"]["state"], "running")
        # a script that has not passed its time limit answers nobody -BUSY
        nodes, edges, root = G.hang_graph({"lwp": 17351, "frames": ["luaV_execute"]}, dict(exe, timedout=False), clients, 1)
        self.assertNotIn(("client:70", "client:64"), [(f, t) for f, t, k, o, s in edges])

    def test_type_tag_and_donor_loaded(self):
        self.assertEqual(C.type_tag("struct hashtable"), ("struct", "hashtable"))
        self.assertEqual(C.type_tag("bucket"), ("", "bucket"))
        d = "/var/cache/dbcanvas/valkey-donor/9.1.5-1.el9-aarch64/valkey-server"
        self.assertTrue(C.donor_loaded(d, ["/usr/bin/valkey-server", d]))
        self.assertFalse(C.donor_loaded(d, ["/usr/bin/valkey-server", None]))

    def test_maxmemory_policy(self):
        I = H.load_reader("valkey/info.py")
        self.assertEqual(I.maxmemory_policy_name(1792), "noeviction")     # V-6: was shown as the raw 1792
        self.assertEqual(I.maxmemory_policy_name(1029), "allkeys-lru")

    def test_pick_addr_skips_donor(self):
        # V-6/V-2: in an open session NAME resolves to the donor's copy; the .lto_priv.0 one is the core's
        donor, core = C.DONOR_OFFSET + 0x5a0000, 0xaaaab0001000
        self.assertEqual(C.pick_addr([donor, core], lambda a: a == core), core)
        self.assertEqual(C.pick_addr([donor], lambda a: False), None)
        self.assertEqual(C.pick_addr([core + 8, core], lambda a: a == core), core)

    def test_has_sees_anonymous_union(self):
        # V-2: 9.x `union { uint64_t raw_flag; struct ClientFlags flag; }` inside struct client
        class F(object):
            def __init__(self, name, t=None): self.name, self.type = name, t
        class T(object):
            def __init__(self, fs): self.fs = fs
            def strip_typedefs(self): return self
            def fields(self): return self.fs
        cl = T([F("id"), F(None, T([F("raw_flag"), F("flag", T([F("blocked")]))])), F("bstate")])
        class V(object): type = cl
        self.assertTrue(C.has(V(), "flag"))
        self.assertTrue(C.has(V(), "raw_flag"))
        self.assertFalse(C.has(V(), "blocked"))

    def test_script_cmd(self):
        self.assertTrue(C.script_cmd(["EVAL", "x"]))
        self.assertTrue(C.script_cmd(["fcall"]))
        self.assertFalse(C.script_cmd(["BLPOP"]))
        self.assertFalse(C.script_cmd([]))

    def test_top_keys(self):
        K = H.load_reader("valkey/keyspace.py")
        self.assertEqual([k for e, k, n, x in K.top_keys([(5, "a", "", None), (600, "{bar}hash", "", None), (None, "z", "", None)], 2)], ["{bar}hash", "a"])

    def test_newest_stamps(self):
        N = H.load_reader("valkey/now.py")
        self.assertEqual(N.newest_stamps([("a", 1), ("b", 0), ("c", 3)])[0], ("c", 3))


if __name__ == "__main__":
    unittest.main()
