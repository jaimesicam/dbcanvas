# Unit tests of the postgres readers' pure functions, with fixtures from the lab's out/ files
# (coredump-lab-2026-12-19/postgresql). Run: python3 -m unittest discover -s app/core_readers/tests -p 'test_d_*.py'
import os, re, shutil, subprocess, sys, tempfile, unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import d_harness as H

OUT = os.path.join(H.LABS, "postgresql", "out")


def lab(name):
    p = os.path.join(OUT, name)
    if not os.path.exists(p):
        raise unittest.SkipTest("lab output %s not present" % p)
    return H.readf(p)


def locks_from_lab():
    """the shared lock table printed by the lab's 03 script -> blocking_graph input"""
    txt = lab("03-pg-locks-blocking-graph.txt")
    sect = txt.split("== shared lock table", 1)[1].split("== fast-path", 1)[0]
    by = {}
    order = []
    for line in sect.splitlines()[2:]:
        m = re.match(r"^(\d+)\s+(.{46})\s(\S+)\s+([tf])\s*(?:(\S+ \S+)\s+\(queue position (\d+)\))?", line)
        if not m: continue
        pid, tag, mode, granted, ws, q = m.groups()
        tag = tag.strip()
        if tag not in by: by[tag] = {"tag": tag, "holders": [], "waiters": []}; order.append(tag)
        if granted == "t":
            mask = 0
            for mm in mode.split(","): mask |= 1 << H_PG.LOCKMODES.index(mm)
            by[tag]["holders"].append((int(pid), mask, int(pid)))
        else:
            by[tag]["waiters"].append((int(q), (int(pid), H_PG.LOCKMODES.index(mode), 0, int(pid))))
    out = []
    for t in order:
        L = by[t]; L["waiters"] = [w for q, w in sorted(L["waiters"])]
        out.append(L)
    return out


H_PG = H.load_reader("postgres/locks.py")


def H_write(p, s):
    with open(p, "w") as f:
        f.write(s)


class Postgres(unittest.TestCase):
    def test_blocking_graph_equals_pg_blocking_pids(self):
        blocked, why, roots, cycle = H_PG.blocking_graph(locks_from_lab())
        want = re.search(r"pg_blocking_pids equivalent: (.*)", lab("03-pg-locks-blocking-graph.txt")).group(1)
        got = "  ".join("%d:{%s}" % (p, ",".join(str(b) for b in sorted(set(b for b, r in blocked[p])))) for p in sorted(blocked))
        self.assertEqual(got, want.strip())
        self.assertEqual(roots, [3060, 3061])
        self.assertEqual(cycle, [])
        self.assertEqual(H_PG.behind_count(blocked, 3060), 3)
        self.assertEqual(H_PG.behind_count(blocked, 3061), 3)
        t = "\n".join(H_PG.tree_lines(blocked, roots))
        self.assertIn("3060   [ROOT]", t)
        self.assertIn("            `- 3137", t)

    def test_deadlock_has_no_root(self):
        locks = [{"tag": "a", "holders": [(1, 1 << 8, 1)], "waiters": [(2, 8, 0, 2)]},
                 {"tag": "b", "holders": [(2, 1 << 8, 2)], "waiters": [(1, 8, 0, 1)]}]
        blocked, why, roots, cycle = H_PG.blocking_graph(locks)
        self.assertEqual(roots, [])
        self.assertEqual(cycle, [1, 2])

    def test_lsn_from_bytepos(self):
        txt = lab("05-wal-checkpoint-replication.txt")
        m = re.search(r"insert position\s+(\S+)\s+\(pg_current_wal_insert_lsn; CurrBytePos=(\d+)\)", txt)
        self.assertEqual(H_PG.lsn(H_PG.bytepos2lsn(int(m.group(2)), True)), m.group(1))
        self.assertEqual(H_PG.bytepos2lsn(0, False), 40)            # first record after the long page header

    def test_timestamps(self):
        self.assertIsNone(H_PG.ts_unix(0))
        # 2026-12-19 09:43:06.491473Z as TimestampTz
        us = (1797673386 - H_PG.PG_EPOCH) * 1000000 + 491473
        self.assertEqual(H_PG.ts_text(us), "2026-12-19 09:43:06.491Z")

    def test_wait_class(self):
        self.assertEqual(H_PG.wait_class(0x03000004)[1], "Lock")
        self.assertEqual(H_PG.wait_class(0x06000000)[1], "Client")
        self.assertEqual(H_PG.camel("BUFFILE_WRITE"), "BuffileWrite")

    def test_secrets(self):
        self.assertFalse(H_PG.guc_is_secret("password_encryption"))
        self.assertTrue(H_PG.guc_is_secret("ssl_passphrase_command"))
        self.assertTrue(H_PG.guc_is_secret("ldap_bind_password"))
        self.assertFalse(H_PG.guc_is_secret("work_mem"))
        self.assertEqual(H_PG.mask_conninfo("host=a user=r password='x y' port=5"), "host=a user=r password=******** port=5")
        self.assertEqual(H_PG.mask_statement("ALTER ROLE app PASSWORD 'secret'"), "ALTER ROLE app PASSWORD '********'")
        self.assertEqual(H_PG.mask_value("abc"), "******** (set, 3 bytes)")

    def test_locktag_text(self):
        self.assertEqual(H_PG.locktag_text("tuple", 5, 16426, 0, 1), "tuple db=5 rel=16426 tuple=(0,1)")
        self.assertEqual(H_PG.locktag_text("transactionid", 691, 0, 0, 0), "transactionid xid=691")

    def test_sockaddr(self):
        A = H.load_reader("postgres/activity.py")
        import struct
        b = struct.pack("<H", 2) + struct.pack(">H", 57424) + bytes([10, 112, 5, 5]) + b"\0" * 20
        self.assertEqual(A.sockaddr_bytes(b, 16), "10.112.5.5:57424")
        self.assertEqual(A.sockaddr_bytes(struct.pack("<H", 1) + b"\0" * 26, 110), "[local]")
        self.assertEqual(A.sockaddr_bytes(b, 0), "")
        self.assertEqual(A.state_name("STATE_IDLEINTRANSACTION"), "idle in transaction")

    def test_elf_object_symbols(self):
        if not shutil.which("gcc"): self.skipTest("no gcc")
        d = tempfile.mkdtemp()
        src = os.path.join(d, "s.c")
        H_write(src, "static int CheckpointerShmem = 7; int *p = &CheckpointerShmem; int main(){return *p;}\n")
        subprocess.check_call(["gcc", "-O0", "-o", os.path.join(d, "s"), src])
        syms = H_PG.elf_object_symbols(H.readf(os.path.join(d, "s"), "rb"))
        self.assertIn("CheckpointerShmem", syms)
        self.assertGreater(syms["CheckpointerShmem"], 0)
        self.assertEqual(H_PG.elf_object_symbols(b"not an elf"), {})

    def test_newest(self):
        N = H.load_reader("postgres/now.py")
        self.assertEqual(N.newest([(3.0, "c"), (1.0, "a"), (None, "x"), (2.0, "b")], 2), [(2.0, "b"), (3.0, "c")])

    def test_guc_units(self):
        self.assertEqual(H_PG.guc_unit(0x01000000), "kB")
        self.assertEqual(H_PG.guc_unit(0x10000000), "ms")
        self.assertEqual(H_PG.guc_unit(0), "")


if __name__ == "__main__":
    unittest.main()
