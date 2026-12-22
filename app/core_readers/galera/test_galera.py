# Tests of the galera readers' pure functions, with fixtures cut from the PXC lab's outputs
# (coredump-lab-2026-12-19/pxc/out: s1 healthy, s2 flow control, s4 non-Primary), plus checks that every
# reader carries the same common block and compiles, and a gdb smoke run on a small C core when gdb and gcc exist.
#   python3 app/core_readers/galera/test_galera.py            run
#   GALERA_SYNC=1 python3 app/core_readers/galera/test_galera.py   copy _galera.py into every reader first
import glob, importlib.util, io, json, os, py_compile, re, shutil, struct, subprocess, sys, tempfile, unittest

HERE = os.path.dirname(os.path.abspath(__file__))
TD = os.path.join(HERE, "testdata")
READERS = ["state", "view", "gcomm", "flow", "monitors", "sessions", "errorlog"]
BEGIN, END = "# >>> galera common", "# <<< galera common"


def common_text():
    s = open(os.path.join(HERE, "_galera.py")).read()
    return s[s.index(BEGIN):s.index(END) + len(END)]


def block_of(text):
    return text[text.index(BEGIN):text.index(END) + len(END)]


def sync():
    c = common_text()
    for r in READERS:
        p = os.path.join(HERE, r + ".py"); s = open(p).read()
        s2 = s.replace(block_of(s), c)
        if s2 != s:
            open(p, "w").write(s2); print("synced", p)


def load_common():
    spec = importlib.util.spec_from_file_location("galera_common", os.path.join(HERE, "_galera.py"))
    m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
    return m


G = load_common()


def td(name):
    with open(os.path.join(TD, name)) as f:
        return f.read()


def log_rows(text):
    """lab 06 output lines -> (ts_us, subsys, msg)"""
    import datetime
    out = []
    for ln in text.splitlines():
        m = re.match(r"(\d{4}-\d\d-\d\dT[\d:.]+)Z (\S+)\s+(.*)", ln)
        if m:
            t = datetime.datetime.strptime(m.group(1), "%Y-%m-%dT%H:%M:%S.%f").replace(tzinfo=datetime.timezone.utc)
            out.append((int(t.timestamp() * 1e6), m.group(2), m.group(3)))
    return out


class Pure(unittest.TestCase):
    def test_uuid(self):
        b = bytes.fromhex("2ede0821fb9111f1b5d57b26dac075a3")
        u = G.uuid_str(b)
        self.assertEqual(u, "2ede0821-fb91-11f1-b5d5-7b26dac075a3")
        self.assertEqual(G.gcomm_short(u), "2ede0821-b5d5")
        self.assertIn(G.gcomm_short(u), td("s4-errorlog.txt"))      # the form gcomm logs use
        self.assertRaises(ValueError, G.uuid_str, b[:15])

    def test_norm_seqno(self):
        self.assertEqual(G.norm_seqno(4294967295), -1)               # s4 gcs conf_id
        self.assertEqual(G.norm_seqno(18446744073709551615), -1)      # undefined trx id
        self.assertEqual(G.norm_seqno(584446), 584446)

    def test_state_names(self):
        self.assertEqual(G.state_name("server", "wsrep::server_state::s_synced"), "Synced")
        self.assertEqual(G.state_name("gcs_node", "GCS_NODE_STATE_NON_PRIM"), "non-Primary")
        self.assertEqual(G.state_name("gcs_conn", "GCS_CONN_OPEN"), "Open (non-Primary)")
        self.assertEqual(G.state_name("gmcast", "gcomm::gmcast::Proto::S_HANDSHAKE_WAIT"), "handshake wait (reconnecting)")
        self.assertEqual(G.state_name("trx", "wsrep::transaction::s_ordered_commit"), "ordered commit")
        self.assertEqual(G.state_name("client_mode", "m_high_priority"), "applier")
        self.assertEqual(G.state_name("repl", "S_UNKNOWN_NEW"), "S_UNKNOWN_NEW")   # unknown passes through

    def test_gvwstate_render_s1_identical(self):
        # s1: the lab printed memory in the file's layout and it was identical to gvwstate.dat
        mem = G.parse_gvwstate(td("s1-gvwstate-memory.txt"))
        out = G.render_gvwstate(mem["my_uuid"], mem["view_type"], mem["view_uuid"], mem["seq"], mem["bootstrap"], mem["members"])
        self.assertEqual(out, td("s1-gvwstate.dat"))
        diffs, verdict = G.compare_gvwstate(mem, G.parse_gvwstate(td("s1-gvwstate.dat")))
        self.assertEqual(diffs, []); self.assertIn("identical", verdict)

    def test_gvwstate_s4_nonprim_vs_file(self):
        mem = G.parse_gvwstate(td("s4-gvwstate-memory.txt"))
        disk = G.parse_gvwstate(td("s4-gvwstate.dat"))
        self.assertEqual((mem["view_type"], mem["seq"], len(mem["members"])), ("V_NON_PRIM", 12, 1))
        self.assertEqual((disk["view_type"], disk["seq"], len(disk["members"])), ("V_PRIM", 11, 3))
        diffs, verdict = G.compare_gvwstate(mem, disk)
        self.assertEqual(set(d[0] for d in diffs), {"view_type", "view_uuid", "seq", "members"})
        self.assertIn("written only for primary views", verdict)
        # render takes the type by name or number
        self.assertIn("view_id: 2 ", G.render_gvwstate(mem["my_uuid"], 2, mem["view_uuid"], 12, 0, mem["members"]))

    def test_grastate(self):
        d = G.parse_grastate(td("s4-grastate.dat"))
        self.assertEqual(d["uuid"], "2ede90ae-fb91-11f1-8dbd-672fd645a6bf")
        self.assertEqual(d["seqno"], -1); self.assertEqual(d["safe_to_bootstrap"], 0); self.assertEqual(d["version"], "2.1")

    def test_flow_s2(self):
        who, txt = G.fc_verdict(1, 1, 13, 2, 2, True)
        self.assertEqual(who, "self"); self.assertIn("13", txt)
        self.assertEqual(G.fc_verdict(0, 2, 0, 100, 100, True)[0], "others")
        self.assertEqual(G.fc_verdict(0, 0, 0, 100, 100, False)[0], None)

    def test_member_lag_s2(self):
        txt = td("s2-group.txt")
        act = int(re.search(r"act_id=(\d+)", txt.split("core state=")[1]).group(1))
        nodes = [{"name": m.group(1), "last_applied": int(m.group(2))}
                 for m in re.finditer(r"\]\*?\s+(\S+) .*last_applied=(\d+)", txt)]
        lag = {n["name"]: n["lag"] for n in G.member_lag(act, nodes)}
        self.assertEqual(lag, {"pxc-1": 41, "pxc-2": 126, "pxc-3": 41})   # pxc-2 is the slowest = group last_applied
        self.assertIsNone(G.member_lag(584446, [{"name": "x", "last_applied": 0}])[0]["lag"])

    def test_errorlog_s4_episode_and_anchor(self):
        rows = log_rows(td("s4-errorlog.txt"))
        self.assertGreater(len(rows), 100)
        ev = sorted([(t, s, m, G.classify_wsrep(s, m)) for t, s, m in rows if G.classify_wsrep(s, m)], key=lambda x: x[0])
        ep = G.episode(ev)
        kinds = [x[3] for x in ep]
        self.assertIn("suspect", kinds); self.assertIn("inactive", kinds); self.assertIn("non-primary", kinds)
        np = [x for x in ep if x[3] == "non-primary"][0]
        self.assertEqual(G.utc_text(np[0], 3), "2026-12-19T16:29:38.814Z")
        self.assertEqual(G.utc_text(ep[0][0], 0)[:16], "2026-12-19T16:29")
        # Galera clock alignment: s4 now(mono) and the evs previous views ("at N s ago")
        pv_txt = td("s4-evs-previous-views.txt")
        now = int(re.search(r"now\(mono\) = (\d+)", pv_txt).group(1))
        pv = [(m.group(1), m.group(2), int(m.group(3)), now - int(float(m.group(4)) * 1e9))
              for m in re.finditer(r"previous view (\S+) (\S+) seq=(\d+)\s+at ([\d.]+)s ago", pv_txt)]
        a = G.anchor_wall(rows, pv, now)
        self.assertEqual(a["view"], "2ede0821-b5d5:11")
        # SIGABRT at 16:29:42.98, process gone 2.4 s later: Galera's newest stamp lies in between
        t = G.utc_text(a["now_utc_us"], 3)
        self.assertTrue("2026-12-19T16:29:42.9" <= t <= "2026-12-19T16:29:45.5", t)

    def test_classify(self):
        self.assertEqual(G.classify_wsrep("Galera", "Non-primary view"), "non-primary")
        self.assertEqual(G.classify_wsrep("Galera", "declaring node with index 1 suspected, timeout PT5S"), "suspect")
        self.assertEqual(G.classify_wsrep("WSREP", "Server status change joiner -> initializing"), "state")
        self.assertIsNone(G.classify_wsrep("InnoDB", "Buffer pool(s) load completed"))

    def test_classify_config_dump(self):
        # PXC 5: the startup options line is not a non-Primary event
        msg = ("Passing config to GCS: base_dir = /var/lib/mysql/; base_host = 10.0.0.1; evs.inactive_timeout = PT15S; "
               "pc.ignore_sb = false; pc.npvo = false; pc.wait_prim = true; pc.weight = 1; protonet.backend = asio")
        self.assertIsNone(G.classify_wsrep("WSREP", msg))
        self.assertEqual(G.classify_wsrep("WSREP", "Received NON-PRIMARY."), "non-primary")

    def test_flow_headline_and_validation(self):
        # PXC 6: stop_sent_=1 is flow control on, asked by this node
        self.assertEqual(G.fc_state(1, 0, False), "ON (requested by this node)")
        self.assertEqual(G.fc_state(0, 2, False), "ON (requested by 2 member(s))")
        self.assertEqual(G.fc_state(0, 0, None), "off")
        # PXC 12: stale quorum marked; reconnect links are not "0.0 s ago"; absurd window not shown
        self.assertIn("stale", G.quorum_text("true", 21, 2, 5))
        self.assertNotIn("stale", G.quorum_text("true", 21, 5, 5))
        s, r = G.link_times("S_HANDSHAKE_WAIT", 100, 100, 100)
        self.assertNotIn("0.0 s ago", r)
        self.assertIn("reconnect attempt", s)
        self.assertEqual(G.link_times("S_OK", 100, 50, 1000000100), ("1.0 s ago", "1.0 s ago"))
        self.assertIsNone(G.plausible_count(1227612908))
        self.assertIsNone(G.plausible_count(-1))
        self.assertEqual(G.plausible_count(3.0), 3)
        # PXC 11: the event scheduler's uninitialised wsrep_info
        self.assertEqual(G.printable_or_empty("=\xc2\x89\xc3\xbc%"), "")
        self.assertEqual(G.printable_or_empty("wsrep: committed write set (5)"), "wsrep: committed write set (5)")

    def test_pt_load(self):
        # ELF64 LE header + 2 PT_LOAD: one dumped, one with filesz 0 (a MAP_SHARED file mapping)
        ph = [(1, 6, 0x1000, 0x400000, 0, 0x1000, 0x1000, 0x1000), (1, 6, 0x2000, 0xffff74b2a000, 0, 0, 0x8000000, 0x1000)]
        h = bytearray(64); h[:6] = b"\x7fELF\x02\x01"
        struct.pack_into("<Q", h, 0x20, 64); struct.pack_into("<HH", h, 0x36, 56, len(ph))
        body = b"".join(struct.pack("<IIQQQQQQ", *p) for p in ph)
        f = io.BytesIO(bytes(h) + body)
        self.assertTrue(G.pt_load_has_bytes(f, 0x400010))
        self.assertFalse(G.pt_load_has_bytes(f, 0xffff74b2a000 + 64))
        self.assertIsNone(G.pt_load_has_bytes(f, 0x10))

    def test_secs_ago(self):
        self.assertEqual(G.fmt_ago(0, 5), "never")
        self.assertEqual(G.fmt_ago(103337023646687, 103337523646687), "0.5 s ago")
        self.assertEqual(G.fmt_ago(103338023646687, 103337523646687), "in 0.5 s")


class Files(unittest.TestCase):
    def test_wording_leftovers(self):
        # PXC re-test: "reconnect: retry 7, next 1.5 s ago"; history "... -> Connected (not in a primary
        # component) -> Connected (not in a primary component)"
        self.assertEqual(G.fmt_due(10 * 10**9, 11500 * 10**6), "due 1.5 s before the core")
        self.assertEqual(G.fmt_due(13 * 10**9, 11500 * 10**6), "in 1.5 s")
        self.assertEqual(G.dedupe_runs(["Synced", "Connected", "Connected"]), ["Synced", "Connected"])
        self.assertEqual(G.dedupe_runs(["A", "B", "A"]), ["A", "B", "A"])

    def test_common_block_in_sync(self):
        c = common_text()
        for r in READERS:
            s = open(os.path.join(HERE, r + ".py")).read()
            self.assertEqual(block_of(s), c, "%s.py: run GALERA_SYNC=1 python3 test_galera.py" % r)
            self.assertIn("# @@LIB@@", s)
            self.assertLess(s.index("# @@LIB@@"), s.index(BEGIN))

    def test_compile(self):
        for r in READERS + ["_galera"]:
            py_compile.compile(os.path.join(HERE, r + ".py"), doraise=True)

    def test_yaml(self):
        for r in READERS:
            y = open(os.path.join(HERE, r + ".yaml")).read()
            for k in ("id", "title", "engine", "products", "needs", "cost", "versions", "after", "view", "script"):
                self.assertRegex(y, r"(?m)^%s:" % k, r)
            self.assertIn("id: galera.%s\n" % r, y)
            self.assertIn("script: %s.py\n" % r, y)
            self.assertIn('RID = "galera.%s"' % r, open(os.path.join(HERE, r + ".py")).read())


def inlined(reader):
    """the script as the loader serves it: _lib/inline.py (the reference inliner) expands # @@LIB@@"""
    spec = importlib.util.spec_from_file_location("dbc_inline", os.path.join(HERE, "..", "_lib", "inline.py"))
    m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
    with open(os.path.join(HERE, reader + ".py")) as f:
        return m.expand(f.read())


def check_envelope(d):
    spec = importlib.util.spec_from_file_location("dbc_check", os.path.join(HERE, "..", "_lib", "tests", "check_envelope.py"))
    m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
    return m.validate(d)


@unittest.skipUnless(shutil.which("gdb") and shutil.which("gcc"), "needs gdb and gcc")
class GdbSmoke(unittest.TestCase):
    """no Galera core here: on a plain C core every reader must still print its one line, say why, not crash"""
    @classmethod
    def setUpClass(cls):
        cls.d = tempfile.mkdtemp()
        src = os.path.join(cls.d, "t.c")
        open(src, "w").write("#include <stdlib.h>\nint main(){abort();}\n")
        subprocess.check_call(["gcc", "-g", "-o", os.path.join(cls.d, "t"), src])
        subprocess.call(["gdb", "-q", "-batch", "-nx", "-ex", "run", "-ex", "gcore %s/core" % cls.d, os.path.join(cls.d, "t")],
                        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        cls.core = os.path.join(cls.d, "core")

    def test_readers(self):
        if not os.path.exists(self.core):
            self.skipTest("gcore failed here")
        for r in READERS:
            p = os.path.join(self.d, r + ".py"); open(p, "w").write(inlined(r))
            out = subprocess.run(["gdb", "-q", "-batch", "-nx", "-ex", "set pagination off", "-x", p,
                                  os.path.join(self.d, "t"), self.core], capture_output=True, text=True, timeout=120).stdout
            lines = [l for l in out.splitlines() if l.startswith("<<DBCANVAS galera.%s>> " % r)]
            self.assertEqual(len(lines), 1, out[-2000:])
            env = json.loads(lines[0].split(">> ", 1)[1])
            self.assertEqual(env["reader"], "galera." + r)
            self.assertEqual(check_envelope(env), [], r)
            self.assertTrue(env.get("errors") or env.get("notes"), env)
            if r != "sessions":
                self.assertFalse(env["ok"], r)       # nothing Galera in a plain C core

    def test_fallback_globals_without_debuginfo(self):
        """mysqld's cached status globals, read by cast from typeless ELF symbols (built without -g)"""
        d = self.d
        open(os.path.join(d, "w.c"), "w").write(
            '#include <stdlib.h>\nconst char *wsrep_cluster_status = "non-Primary";\nlong wsrep_cluster_conf_id = -1;\n'
            'const char *wsrep_cluster_state_uuid = "2ede90ae-fb91-11f1-8dbd-672fd645a6bf";\nlong wsrep_cluster_size = 1;\n'
            'int main(){abort();}\n')
        subprocess.check_call(["gcc", "-O0", "-o", os.path.join(d, "w"), os.path.join(d, "w.c")])
        subprocess.call(["gdb", "-q", "-batch", "-nx", "-ex", "run", "-ex", "gcore %s/wcore" % d, os.path.join(d, "w")],
                        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        if not os.path.exists(os.path.join(d, "wcore")):
            self.skipTest("gcore failed here")
        p = os.path.join(d, "view.py"); open(p, "w").write(inlined("view"))
        out = subprocess.run(["gdb", "-q", "-batch", "-nx", "-x", p, os.path.join(d, "w"), os.path.join(d, "wcore")],
                             capture_output=True, text=True, timeout=120).stdout
        env = json.loads([l for l in out.splitlines() if l.startswith("<<DBCANVAS galera.view>> ")][0].split(">> ", 1)[1])
        self.assertTrue(env["ok"])
        self.assertEqual(check_envelope(env), [])
        c = env["facts"]["cluster"]
        self.assertEqual((c["status"], c["conf_id"], c["primary"], c["size"]), ("non-Primary", -1, False, 1))
        kvs = {i["label"]: i["value"] for i in env["sections"][0]["items"]}
        self.assertEqual(kvs["wsrep_cluster_state_uuid"], "2ede90ae-fb91-11f1-8dbd-672fd645a6bf")


if __name__ == "__main__":
    if os.environ.get("GALERA_SYNC"):
        sync()
    unittest.main(verbosity=1)
