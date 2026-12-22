# Unit tests of the valkey readers' pure functions, with fixtures from the lab's out/ files
# (coredump-lab-2026-12-19/valkey). Memory-reading helpers run against a fake memory.
import os, re, struct, sys, unittest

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
        self.assertEqual(C.vk_mask_argv(["AUTH", "user", "pw"]), ["AUTH", "********", "********"])
        self.assertEqual(C.vk_mask_argv(["HELLO", "3", "AUTH", "default", "pw"]), ["HELLO", "3", "AUTH", "********", "********"])
        self.assertEqual(C.vk_mask_argv(["MIGRATE", "h", "6379", "", "0", "5000", "AUTH", "pw", "KEYS", "k"]),
                         ["MIGRATE", "h", "6379", "", "0", "5000", "AUTH", "********", "KEYS", "k"])
        self.assertEqual(C.vk_mask_argv(["MIGRATE", "h", "6379", "", "0", "5000", "AUTH2", "u", "pw", "KEYS", "k"]),
                         ["MIGRATE", "h", "6379", "", "0", "5000", "AUTH2", "u", "********", "KEYS", "k"])
        self.assertEqual(C.vk_mask_argv(["ACL", "SETUSER", "bob", "on", ">secret", "#abc", "~*"]),
                         ["ACL", "SETUSER", "bob", "on", ">********", "#********", "~*"])
        self.assertEqual(C.vk_mask_argv(["CONFIG", "SET", "requirepass", "x", "maxmemory", "1gb"]), ["CONFIG", "SET", "requirepass", "********", "maxmemory", "1gb"])
        self.assertEqual(C.vk_mask_argv(["EVAL", "local n=0 while true do n=n+1 end", "1", "{bar}k1"]), ["EVAL", "local n=0 while true do n=n+1 end", "1", "{bar}k1"])
        self.assertTrue(C.mask_raw("*2\r\n$4\r\nAUTH\r\n").startswith("[hidden"))
        self.assertEqual(C.mask_val("abcd"), "******** (set, 4 bytes)")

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
        self.assertEqual(e[("client:709", "client:708")][0], "lock")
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

    def test_top_keys(self):
        K = H.load_reader("valkey/keyspace.py")
        self.assertEqual([k for e, k, n, x in K.top_keys([(5, "a", "", None), (600, "{bar}hash", "", None), (None, "z", "", None)], 2)], ["{bar}hash", "a"])

    def test_newest_stamps(self):
        N = H.load_reader("valkey/now.py")
        self.assertEqual(N.newest_stamps([("a", 1), ("b", 0), ("c", 3)])[0], ("c", 3))


if __name__ == "__main__":
    unittest.main()
