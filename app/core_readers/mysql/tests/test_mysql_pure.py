# Unit tests of the pure (gdb-free) parts of the mysql.* readers, with fixtures taken from the
# MySQL core-dump lab's outputs (coredump-lab-2026-12-19/mysql/out, mysql-hang/out).
# Run: python3 -m unittest discover -s app/core_readers/mysql/tests -v
import importlib.util, os, struct, unittest

HERE = os.path.dirname(os.path.abspath(__file__))
MYSQL = os.path.dirname(HERE)
READERS = ["binlog", "errorlog", "mdl", "replication", "rowlocks", "server", "server_memory", "sessions"]


def load(name):
    spec = importlib.util.spec_from_file_location("reader_" + name, os.path.join(MYSQL, name + ".py"))
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)          # gdb is absent: only definitions run
    return m


M = dict((n, load(n)) for n in READERS)
C = load("_common")
UUID = "4c820202-fb8f-11f1-8026-620b3a220821"


class CommonBlock(unittest.TestCase):
    def block(self, src):
        b = src.index("# ---- mysql common begin ----")
        e = src.index("# ---- mysql common end ----")
        return src[b:e]

    def test_every_reader_carries_the_same_block(self):
        ref = self.block(open(os.path.join(MYSQL, "_common.py")).read())
        for n in READERS:
            src = open(os.path.join(MYSQL, n + ".py")).read()
            self.assertEqual(self.block(src), ref, "%s.py: common block out of date: run _common.py --sync" % n)
            self.assertIn("# @@LIB@@", src)

    def test_yaml_next_to_every_reader(self):
        for n in READERS:
            y = open(os.path.join(MYSQL, n + ".yaml")).read()
            for k in ("id:", "title:", "engine: mysql", "needs:", "cost:", "versions:", "view:", "script: %s.py" % n):
                self.assertIn(k, y, "%s.yaml lacks %s" % (n, k))
            self.assertIn('"8.4.13"', y)


class Common(unittest.TestCase):
    def test_mask_sql(self):
        f = C.mmask_sql
        self.assertEqual(f("CREATE USER IF NOT EXISTS 'labapp'@'%' IDENTIFIED BY 'S3cr3t!'"),
                         "CREATE USER IF NOT EXISTS 'labapp'@'%' IDENTIFIED BY <secret>")
        self.assertEqual(f("ALTER USER u IDENTIFIED WITH caching_sha2_password BY 'x''y'"),
                         "ALTER USER u IDENTIFIED WITH caching_sha2_password BY <secret>")
        self.assertIn("SOURCE_PASSWORD=<secret>", f("CHANGE REPLICATION SOURCE TO SOURCE_USER='repl', SOURCE_PASSWORD='abc'"))
        self.assertEqual(f("SET PASSWORD FOR 'a'@'%' = 'pw'"), "SET PASSWORD FOR 'a'@'%' = <secret>")
        self.assertNotIn("abcdef", f("CHANGE MASTER TO MASTER_PASSWORD = 'abcdef"))     # truncated text
        q = "UPDATE lab.acct SET bal=bal+1 WHERE id=5"
        self.assertEqual(f(q), q)
        self.assertEqual(f(""), "")

    def test_sockaddr(self):
        b = struct.pack("<H", 2) + struct.pack(">H", 43712) + bytes([127, 0, 0, 1]) + b"\0" * 20
        self.assertEqual(C.msockaddr(b), "127.0.0.1:43712")
        self.assertIsNone(C.msockaddr(b"\0" * 28))       # Vio::remote not filled (8.4, accepted TCP)
        v6 = struct.pack("<H", 10) + struct.pack(">H", 3306) + b"\0" * 4 + b"\0" * 10 + b"\xff\xff" + bytes([10, 0, 0, 7]) + b"\0" * 4
        self.assertEqual(C.msockaddr(v6), "10.0.0.7:3306")

    def test_time(self):
        self.assertEqual(C.miso(1797672833.0), "2026-12-19T09:33:53.000Z")
        self.assertEqual(C.miso(1797673990.309), "2026-12-19T09:53:10.309Z")
        self.assertEqual(C.mns(1797673360000000000), 1797673360.0)      # system_clock ns (8.4)
        self.assertEqual(C.mns(1797673360), 1797673360.0)               # time_t (older)
        self.assertEqual(C.msince(100.0, 40.5), 59.5)
        self.assertIsNone(C.msince(None, 1))


class Mdl(unittest.TestCase):
    SR, SU, SNRW, X, SW = 3, 6, 9, 10, 4

    def test_key(self):
        f = M["mdl"].mdl_key_split
        self.assertEqual(f(b"\x04lab\x00t1\x00", 3), (4, "lab", "t1"))
        self.assertEqual(f(b"\x0a\x00app:nightly-job\x00", 0), (10, "", "app:nightly-job"))
        self.assertEqual(f(b"\x04lab\x00locked_tbl\x00junk", 3, 10), (4, "lab", "locked_tbl"))
        self.assertEqual(M["mdl"].mdl_obj_text("TABLE", "lab", "t1"), "TABLE lab.t1")
        self.assertEqual(M["mdl"].mdl_obj_text("USER_LEVEL_LOCK", "", "app:nightly-job"), "USER_LEVEL_LOCK app:nightly-job")

    def test_blockers_lab_t1(self):
        # 01-mdl.source-core1: lab.t1 granted SR (conn 123, fast path) + SU (conn 124); waiting #1 X (124), SR 128, 127, 126
        m = M["mdl"]
        granted = [(123, self.SR, "TRANSACTION", True), (124, self.SU, "TRANSACTION", False)]
        waiting = [(124, self.X), (128, self.SR), (127, self.SR), (126, self.SR)]
        allbits = (1 << 11) - 1
        # ALTER's X conflicts with every granted type; its own SU does not count
        self.assertEqual(m.mdl_blockers(124, self.X, granted, waiting, allbits, 0), [(123, "holds", self.SR, "TRANSACTION")])
        # a probe's SR is compatible with the granted SR/SU, but the PENDING X ahead blocks it
        ginc_sr = (1 << self.X) | (1 << self.SNRW)
        winc_sr = 1 << self.X
        for probe in (128, 127, 126):
            self.assertEqual(m.mdl_blockers(probe, self.SR, granted, waiting, ginc_sr, winc_sr), [(124, "pending", self.X, None)])

    def test_roots_lab(self):
        edges = {124: [123], 128: [124], 127: [124], 126: [124], 172: [135], 139: [137]}
        self.assertEqual(M["mdl"].wait_roots(edges), {123: 4, 135: 1, 137: 1})

    def test_edge_kind(self):
        k = M["mdl"].mdl_edge_kind
        self.assertEqual(k("USER_LEVEL_LOCK", "EXPLICIT"), "user lock")
        self.assertEqual(k("TABLE", "EXPLICIT"), "table lock")            # LOCK TABLES (core: EXPLICIT)
        self.assertEqual(k("GLOBAL", "EXPLICIT"), "table lock")           # FTWRL
        self.assertEqual(k("TABLE", "TRANSACTION"), "metadata lock")
        self.assertEqual(k("TABLE", None, pending=True), "metadata lock")
        self.assertEqual(M["mdl"].mdl_type_name("MDL_SHARED_READ"), "SHARED_READ")


class Rowlocks(unittest.TestCase):
    R = None

    def setUp(self):
        self.R = M["rowlocks"]

    def tm(self, mode, *flags, wait=False):
        r = self.R
        v = {"IS": 0, "IX": 1, "S": 2, "X": 3}[mode] | r.LOCK_REC
        for f in flags:
            v |= {"GAP": r.LOCK_GAP, "REC_NOT_GAP": r.LOCK_REC_NOT_GAP, "II": r.LOCK_INSERT_INTENTION}[f]
        return v | (r.LOCK_WAIT if wait else 0)

    def test_mode_names(self):
        r = self.R
        self.assertEqual(r.lock_mode_str(self.tm("X", "REC_NOT_GAP", wait=True)), "X,REC_NOT_GAP")
        self.assertEqual(r.lock_mode_str(self.tm("X")), "X")                       # next-key
        self.assertEqual(r.lock_mode_str(self.tm("S", "REC_NOT_GAP")), "S,REC_NOT_GAP")
        self.assertEqual(r.lock_mode_str(self.tm("X", "GAP", "II")), "X,GAP,INSERT_INTENTION")
        self.assertEqual(r.lock_mode_str(1 | r.LOCK_TABLE), "IX")
        self.assertEqual(r.lock_kind(1 | r.LOCK_TABLE), "TABLE")
        self.assertEqual(r.lock_kind(self.tm("X")), "RECORD")

    def test_has_to_wait(self):
        w = self.R.rec_has_to_wait
        self.assertTrue(w(self.tm("X", "REC_NOT_GAP", wait=True), self.tm("X", "REC_NOT_GAP")))
        self.assertFalse(w(self.tm("S", "REC_NOT_GAP"), self.tm("S", "REC_NOT_GAP")))
        self.assertTrue(w(self.tm("X", wait=True), self.tm("X", "REC_NOT_GAP")))     # lab.w: writers behind the XA trx
        self.assertFalse(w(self.tm("X", "GAP"), self.tm("X")))                       # gap requests never wait
        self.assertTrue(w(self.tm("X", "GAP", "II"), self.tm("S", "GAP")))           # insert intention waits for a gap
        self.assertFalse(w(self.tm("X", "REC_NOT_GAP"), self.tm("X", "GAP")))        # record-only vs gap-only
        self.assertFalse(w(self.tm("X", "GAP", "II"), self.tm("X", "REC_NOT_GAP")))  # gap vs record-only
        self.assertFalse(w(self.tm("X"), self.tm("X", "GAP", "II")))                 # nothing waits for II

    def test_queue_lab_acct(self):
        # 02-rowlocks.source-core1: lab.acct PRIMARY space 3 page 4 heap 6, in queue order
        xr, sr = self.tm("X", "REC_NOT_GAP"), self.tm("S", "REC_NOT_GAP")
        q = [(1654, xr, 6), (1655, xr | self.R.LOCK_WAIT, 6), (1656, xr | self.R.LOCK_WAIT, 6), ("RO", sr | self.R.LOCK_WAIT, 6)]
        b = self.R.queue_blockers(q)
        self.assertEqual(b[1655], [1654])
        self.assertEqual(b[1656], [1654, 1655])
        self.assertEqual(b["RO"], [1654, 1655, 1656])     # data_lock_waits listed 3 blockers for row_share

    def test_queue_lab_w_xa(self):
        x = self.tm("X"); xr = self.tm("X", "REC_NOT_GAP")
        q = [(1663, xr, 2), (1668, x | self.R.LOCK_WAIT, 2), (1679, x | self.R.LOCK_WAIT, 2)]
        b = self.R.queue_blockers(q)
        self.assertEqual(b[1668], [1663])
        self.assertEqual(b[1679], [1663, 1668])

    def test_queue_order(self):
        qo = self.R.queue_order
        self.assertEqual(qo({0xa0, 0xb0, 0xc0}, {0xa0: 0xb0, 0xb0: 0xc0, 0xc0: 0}), [0xa0, 0xb0, 0xc0])
        self.assertEqual(qo({0xa0, 0xb0, 0xc0}, {0xa0: 0xc0, 0xc0: 0xb0, 0xb0: 0}), [0xa0, 0xc0, 0xb0])
        self.assertIsNone(qo({0xa0, 0xb0, 0xc0}, {0xa0: 0, 0xb0: 0, 0xc0: 0}))

    def test_heaps_and_xid(self):
        self.assertEqual(self.R.heaps_of(b"\x40", 8), [6])
        self.assertEqual(self.R.heaps_of(b"\x04\x01", 16), [2, 8])
        self.assertEqual(self.R.xid_text(1, b"xa-lab-1", b""), "formatID=1 gtrid='xa-lab-1' bqual=''")
        self.assertTrue(self.R.xid_text(1, b"MySQLXid\xfc]v\x07\x00\x00\x00\x00\xa1\x12\x02\x00", b"").startswith("internal binlog XA"))
        self.assertEqual(self.R.xid_text(1, b"\x01\x02", b"b"), "formatID=1 gtrid=0x0102 bqual='b'")

    # ---- every locked record (granted locks nobody waits for included)
    def test_bitmap_decoding(self):
        r = self.R
        # a next-key range lock on a page: supremum (1) and heaps 2..4, then heap 9 in the 2nd byte
        self.assertEqual(r.heaps_of(b"\x1e\x02", 16), [1, 2, 3, 4, 9])
        self.assertEqual(r.heaps_of(b"\xff", 3), [0, 1, 2])                # bits past n_bits ignored
        self.assertEqual(r.heaps_of(b"\x80", 64), [7])                      # short bitmap: no IndexError
        self.assertEqual(r.heaps_of(b"", 0), [])
        self.assertEqual(r.heaps_of(b"\x01", None), [])
        bm = bytearray(1024 // 8); bm[1000 >> 3] |= 1 << (1000 & 7)
        self.assertEqual(r.heaps_of(bytes(bm), 1024), [1000])
        self.assertEqual(r.bitmap_bytes(0), 0)
        self.assertEqual(r.bitmap_bytes(1), 1)
        self.assertEqual(r.bitmap_bytes(72), 9)
        self.assertIsNone(r.bitmap_bytes(-1))
        self.assertIsNone(r.bitmap_bytes(r.MAX_N_BITS + 1))                 # a torn lock_t
        self.assertIsNone(r.bitmap_bytes(None))

    def lk(self, trx, tm, space, page, heaps, table="`lab`.`t`", index="PRIMARY"):
        return {"addr": id(heaps), "trx": trx, "tm": tm, "space": space, "page": page, "heaps": heaps,
                "table": table, "index": index}

    def test_records_of_and_rows_without_waiters(self):
        r = self.R
        xr = self.tm("X", "REC_NOT_GAP")
        locks = [self.lk(10, xr, 3, 4, [2, 3]), self.lk(11, self.tm("S", "REC_NOT_GAP"), 3, 4, [3]),
                 {"trx": 10, "tm": 1 | r.LOCK_TABLE, "table": "`lab`.`t`"}]           # a table lock: no record
        recs = r.records_of(locks)
        self.assertEqual(sorted(recs), [(3, 4, 2), (3, 4, 3)])
        keys, more = r.capped_records(recs)
        self.assertEqual((keys, more), ([(3, 4, 2), (3, 4, 3)], 0))
        rows = r.held_rows(recs, keys, lambda t: "trx %d (conn %d)" % (t, t + 100))
        self.assertEqual([(x["record"], x["trx"], x["mode"], x["status"]) for x in rows], [
            ("`lab`.`t`.PRIMARY space 3 page 4 heap 2", "trx 10 (conn 110)", "X,REC_NOT_GAP", "GRANTED"),
            ("`lab`.`t`.PRIMARY space 3 page 4 heap 3", "trx 10 (conn 110)", "X,REC_NOT_GAP", "GRANTED"),
            ("`lab`.`t`.PRIMARY space 3 page 4 heap 3", "trx 11 (conn 111)", "S,REC_NOT_GAP", "GRANTED")])

    def test_held_rows_notes_and_queue_order(self):
        r = self.R
        g = self.lk(1, self.tm("X"), 5, 6, [1]); w = self.lk(2, self.tm("X", "GAP", "II", wait=True), 5, 6, [1])
        gap = self.lk(3, self.tm("S", "GAP"), 5, 7, [4])
        recs = r.records_of([w, g, gap])
        keys, _ = r.capped_records(recs)
        self.assertEqual(keys[0], (5, 6, 1))                                 # the record with a waiter first
        rows = r.held_rows(recs, keys, str, order={(5, 6, 1): [g, w]})
        self.assertEqual([(x["trx"], x["status"]) for x in rows[:2]], [("1", "GRANTED"), ("2", "WAITING")])
        self.assertTrue(rows[0]["note"].startswith("supremum"))
        self.assertEqual(rows[2]["mode"], "S,GAP")
        self.assertEqual(rows[2]["note"], "gap before the record only")

    def test_cap(self):
        r = self.R
        big = self.lk(7, self.tm("X"), 9, 100, list(range(2, 2002)))       # 2000 records on one page
        other = self.lk(7, self.tm("X"), 9, 101, list(range(2, 502)))      # 500 more
        waiter = self.lk(8, self.tm("X", "REC_NOT_GAP", wait=True), 9, 101, [501])
        recs = r.records_of([big, other, waiter])
        self.assertEqual(len(recs), 2500)
        keys, more = r.capped_records(recs, cap=2000)
        self.assertEqual((len(keys), more), (2000, 500))
        self.assertEqual(keys[0], (9, 101, 501))                             # never cut: the waited-for record
        self.assertEqual(keys[1], (9, 100, 2))
        rows = r.held_rows(recs, keys, str)
        self.assertEqual(len(rows), 2001)                                    # 2000 records, one with 2 locks
        text, fact = r.records_summary(len(recs), len(keys), more, cap=2000)
        self.assertEqual(text, "2500 (the first 2000 listed, 500 more not listed)")
        self.assertEqual(fact, {"records": 2500, "listed": 2000, "not_listed": 500, "cap": 2000})
        self.assertEqual(r.records_summary(3, 3, 0)[0], "3")
        self.assertEqual(r.capped_records(recs, cap=0), ([], 2500))
        self.assertEqual(r.REC_LOCK_CAP, 2000)

    def test_unknown_page_ids_sort(self):
        r = self.R
        recs = r.records_of([self.lk(1, self.tm("X"), None, None, [2]), self.lk(2, self.tm("X"), 1, 2, [3])])
        keys, more = r.capped_records(recs)
        self.assertEqual((keys, more), ([(1, 2, 3), (None, None, 2)], 0))
        self.assertIn("space None page None heap 2", r.held_rows(recs, keys, str)[1]["record"])


class Sessions(unittest.TestCase):
    def test_user_vars(self):
        d = M["sessions"].decode_user_var
        self.assertEqual(d("STRING_RESULT", b"hello core", 10), "hello core")
        self.assertEqual(d("INT_RESULT", struct.pack("<q", 42), 8), 42)
        self.assertEqual(d("REAL_RESULT", struct.pack("<d", 1.5), 8), 1.5)
        self.assertEqual(d("DECIMAL_RESULT", b"\0" * 8, 40), "<decimal, 40 bytes>")
        self.assertIsNone(d("STRING_RESULT", None, 0))

    def test_history_ring(self):
        h = M["sessions"].history_order
        self.assertEqual(h(3, True, 10), [3, 4, 5, 6, 7, 8, 9, 0, 1, 2])
        self.assertEqual(h(2, False, 10), [0, 1])
        self.assertEqual(M["sessions"].net_state(2), "writing")


def ring_layout():
    # the same shape as log_sink_pfs_event on LP64 (offsets as gdb would report them)
    return {"ts": 0, "thread": 8, "prio": 16, "prio_size": 8, "code": 24, "code_len": 40, "subsys": 44,
            "subsys_len": 52, "mlen": 56, "hdr": 64}


def ring_event(ts, prio, code, sub, msg, lay):
    h = bytearray(lay["hdr"])
    struct.pack_into("<QQQ", h, 0, ts, 7, prio)
    h[24:24 + len(code)] = code.encode(); struct.pack_into("<I", h, 40, len(code))
    h[44:44 + len(sub)] = sub.encode(); struct.pack_into("<I", h, 52, len(sub))
    struct.pack_into("<I", h, 56, len(msg.encode()))
    b = bytes(h) + msg.encode() + b"\0"
    return b + b"\0" * ((-len(b)) % 8)


HANG = [  # mysql-hang/out/truth-abort-errlog.txt, as the ring holds them (message only)
    (1797676434575008, 1, "MY-012872", "InnoDB", "[FATAL] Semaphore wait has lasted > 60 seconds. We intentionally crash the server because it appears to be hung."),
    (1797676434579627, 1, "MY-013183", "InnoDB", "Assertion failure: srv0srv.cc:2089:ib::fatal triggered thread 281472870956736"),
]


class Errorlog(unittest.TestCase):
    def test_scan_wrapped_ring(self):
        E = M["errorlog"]; lay = ring_layout()
        old = ring_event(1797676400000000, 3, "MY-010116", "Server", "starting as process 25821", lay)
        a = ring_event(*HANG[0], lay=lay); b = ring_event(*HANG[1], lay=lay)
        # newer events at the start, then a partly overwritten old event, then a whole old one
        torn = ring_event(1797676300000000, 2, "MY-000000", "Server", "x" * 40, lay)[:-16] + b"\xff" * 16
        buf = a + b + torn + old + b"\0" * 64
        evs = E.scan_ring(buf, lay)
        self.assertEqual([e["code"] for e in evs], ["MY-010116", "MY-012872", "MY-013183"])
        self.assertEqual(evs[-1]["msg"], HANG[1][4])
        self.assertEqual(evs[0]["off"], len(a) + len(b) + len(torn))

    def test_assertion_8x_with_fatal_reason(self):
        E = M["errorlog"]
        a = E.parse_assertion([(ts, m) for ts, _p, _c, _s, m in HANG])
        self.assertEqual((a["file"], a["line"]), ("srv0srv.cc", 2089))
        self.assertTrue(a["text"].startswith("Semaphore wait has lasted > 60 seconds"))
        self.assertEqual(a["expr"], "ib::fatal triggered")
        self.assertEqual(E.kind_hint(a), "hang-abort")

    def test_assertion_forms(self):
        E = M["errorlog"]
        a = E.parse_assertion([(1, "Assertion failure: btr0cur.cc:336:btr_page_get_prev(get_block->frame) == page_get_page_no(page) thread 140")])
        self.assertEqual((a["file"], a["line"], a["text"]), ("btr0cur.cc", 336, "btr_page_get_prev(get_block->frame) == page_get_page_no(page)"))
        self.assertIsNone(E.kind_hint(a))
        a = E.parse_assertion([(1, "Assertion failure in thread 1407 in file row0ins.cc line 268"), (2, "Failing assertion: !cursor->index->is_committed()")])
        self.assertEqual((a["file"], a["line"], a["text"]), ("row0ins.cc", 268, "!cursor->index->is_committed()"))
        a = E.parse_assertion([(1, "ready for connections"), (2, "[FATAL] Tablespace id 5 in file ./x.ibd is not sensible")])
        self.assertEqual((a["file"], a["text"]), (None, "Tablespace id 5 in file ./x.ibd is not sensible"))
        self.assertIsNone(E.parse_assertion([(1, "ready for connections")]))

    def test_kept(self):
        k = M["errorlog"].in_kept
        self.assertTrue(k(10, 0, 100, 1000)); self.assertFalse(k(200, 0, 100, 1000))
        self.assertTrue(k(900, 800, 100, 1000)); self.assertTrue(k(50, 800, 100, 1000)); self.assertFalse(k(500, 800, 100, 1000))
        self.assertIsNone(k(5, None, 100, 1000))


class Replication(unittest.TestCase):
    def test_gtid_set(self):
        f = M["replication"].format_gtid_set
        self.assertEqual(f({1: [(1, 768131)]}, {1: UUID}), UUID + ":1-768130")          # 06-replication.source-core1
        self.assertEqual(f({1: [(1, 6), (7, 8), (10, 21)]}, {1: UUID}), UUID + ":1-5:7:10-20")
        other = "11111111-2222-3333-4444-555555555555"
        self.assertEqual(f({2: [(3, 4)], 1: [(1, 2)]}, {1: UUID, 2: other}), "%s:3,%s:1" % (other, UUID))
        self.assertEqual(f({1: [(1, 3)]}, {1: UUID + ":nightly"}), UUID + ":nightly:1-2")
        self.assertEqual(f({}, {}), "")

    def test_own_map(self):
        # the retrieved set numbers its sidnos in the relay log's own map: decoding with the global map
        # printed the replica's own UUID in the lab
        f = M["replication"].format_gtid_set
        own = {1: UUID}; glob = {1: "aaaaaaaa-0000-0000-0000-000000000001", 2: UUID}
        self.assertEqual(f({1: [(1, 767192)]}, own), UUID + ":1-767191")
        self.assertNotEqual(f({1: [(1, 767192)]}, glob), UUID + ":1-767191")

    def test_gtid_and_tag(self):
        r = M["replication"]
        self.assertEqual(r.fmt_gtid(1, 66766, {1: UUID}), UUID + ":66766")
        self.assertIsNone(r.fmt_gtid(-2, 0, {}))       # anonymous / none owned
        self.assertTrue(r.valid_tag("nightly_job")); self.assertFalse(r.valid_tag("\x01\x02")); self.assertFalse(r.valid_tag(""))
        self.assertEqual(C.muuid(bytes.fromhex("4c820202fb8f11f18026620b3a220821")), UUID)

    def test_commit_order_replica_lab(self):
        # 06-replication.replica: worker 1 applies 66766 and waits for a row lock; 0, 2, 3 own 66768, 66767,
        # 66769 and wait for the preceding transaction to commit
        ws = [{"id": 0, "gtid": (1, 66768), "co_wait": True, "busy": True},
              {"id": 1, "gtid": (1, 66766), "co_wait": False, "busy": True},
              {"id": 2, "gtid": (1, 66767), "co_wait": True, "busy": True},
              {"id": 3, "gtid": (1, 66769), "co_wait": True, "busy": True}]
        self.assertEqual(M["replication"].commit_order_targets(ws), {0: 2, 2: 1, 3: 0})
        ws2 = [{"id": 0, "gtid": None, "co_wait": True, "busy": True}, {"id": 1, "gtid": None, "co_wait": False, "busy": True}]
        self.assertEqual(M["replication"].commit_order_targets(ws2), {0: 1})


class Server(unittest.TestCase):
    SQL_MODE = ["REAL_AS_FLOAT", "PIPES_AS_CONCAT", "ANSI_QUOTES", "IGNORE_SPACE", "NOT_USED", "ONLY_FULL_GROUP_BY",
                "NO_UNSIGNED_SUBTRACTION", "NO_DIR_IN_CREATE"] + ["NOT_USED_%d" % i for i in range(9, 19)] + [
                "ANSI", "NO_AUTO_VALUE_ON_ZERO", "NO_BACKSLASH_ESCAPES", "STRICT_TRANS_TABLES", "STRICT_ALL_TABLES",
                "NO_ZERO_IN_DATE", "NO_ZERO_DATE", "ALLOW_INVALID_DATES", "ERROR_FOR_DIVISION_BY_ZERO", "TRADITIONAL",
                "NOT_USED_29", "HIGH_NOT_PRECEDENCE", "NO_ENGINE_SUBSTITUTION", "PAD_CHAR_TO_FULL_LENGTH",
                "TIME_TRUNCATE_FRACTIONAL"]

    def test_sql_mode_lab(self):
        # 05-server.source-core1 printed sql_mode 1168113696: the 8.0 default
        self.assertEqual(M["server"].decode_set(1168113696, self.SQL_MODE),
                         "ONLY_FULL_GROUP_BY,STRICT_TRANS_TABLES,NO_ZERO_IN_DATE,NO_ZERO_DATE,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION")

    def test_sum_status(self):
        f = [(0, 8, "i"), (8, 4, "i"), (16, 8, "f")]
        g = struct.pack("<QIId", 39959000, 3, 0, 1.25)
        s1 = struct.pack("<QIId", 422, 1, 0, 0.25)
        t = M["server"].sum_status([g, s1], f)
        self.assertEqual(t[0], 39959422)          # Handler_update matched SHOW GLOBAL STATUS in the lab
        self.assertEqual(t[8], 4)
        self.assertEqual(t[16], 1.5)

    def test_top_digests(self):
        rows = [{"count": 768110, "sum": 593967749557}, {"count": 1, "sum": 60607189488}, {"count": 0, "sum": 10 ** 15},
                {"count": 1, "sum": 47963084856}]
        top = M["server"].top_digests(rows, 2)
        self.assertEqual([r["sum"] for r in top], [593967749557, 60607189488])


class Memory(unittest.TestCase):
    def test_mem_current(self):
        esz = 32
        blob = struct.pack("<QQQQ", 0, 1000, 400, 0) + struct.pack("<QQQQ", 0, 5, 5, 0) + struct.pack("<QQQQ", 0, 70, 0, 0)
        cur = M["server_memory"].mem_current(blob, esz, 3, 8, 16)
        self.assertEqual(cur, {0: 600, 2: 70})
        M["server_memory"].mem_current(blob, esz, 3, 8, 16, cur)
        self.assertEqual(cur, {0: 1200, 2: 140})
        self.assertEqual(M["server_memory"].human(201 * 1024 * 1024), "201.0 MiB")


class Binlog(unittest.TestCase):
    def test_follower_leader(self):
        f = M["binlog"].follower_leader
        self.assertEqual(f({"BINLOG_FLUSH": 113, "SYNC": None, "COMMIT": None}), ("BINLOG_FLUSH", 113))
        self.assertEqual(f({"BINLOG_FLUSH": 113, "SYNC": 120, "COMMIT": 121}), ("COMMIT", 121))
        self.assertEqual(f({}), (None, None))


if __name__ == "__main__":
    unittest.main()
