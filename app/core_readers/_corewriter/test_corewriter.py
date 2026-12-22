#!/usr/bin/env python3
# Unit tests of the core writer's pure functions: python3 -I test_corewriter.py
import importlib.util
import os
import struct
import unittest

_spec = importlib.util.spec_from_file_location("cw", os.path.join(os.path.dirname(os.path.abspath(__file__)), "dbcanvas-corewriter.py"))
cw = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cw)

SMAPS = """\
55d0c0000000-55d0c0001000 r--p 00000000 08:01 1234 /usr/sbin/mysqld
Rss:                   4 kB
Anonymous:             0 kB
VmFlags: rd mr mw me sd
55d0c0001000-55d0c0400000 r-xp 00001000 08:01 1234 /usr/sbin/mysqld
Rss:                1000 kB
Anonymous:             0 kB
VmFlags: rd ex mr mw me sd
55d0c0400000-55d0c0410000 r--p 00400000 08:01 1234 /usr/sbin/mysqld
Anonymous:            64 kB
VmFlags: rd mr mw me ac sd
55d0c0410000-55d0c0420000 rw-p 00410000 08:01 1234 /usr/sbin/mysqld
Anonymous:            64 kB
VmFlags: rd wr mr mw me ac sd
7f0000000000-7f0040000000 rw-p 00000000 00:00 0
Rss:              102400 kB
Swap:               1024 kB
VmFlags: rd wr mr mw me ac sd
7f0040000000-7f0080000000 rw-p 00000000 00:00 0
Rss:              1048576 kB
VmFlags: rd wr mr mw me dd ac sd
7f0080000000-7f0080001000 ---p 00000000 00:00 0
VmFlags: mr mw me sd
7f0090000000-7f00a0000000 rw-s 00000000 00:01 99 /dev/zero (deleted)
VmFlags: rd wr sh mr mw me ms sd
7f00a0000000-7f00a0100000 rw-s 00000000 08:01 77 /var/lib/mongo/data.wt
VmFlags: rd wr sh mr mw me ms sd
7f00b0000000-7f00b0002000 r--p 00000000 00:00 0 [vvar]
VmFlags: rd mr pf io de dd sd
7f00b0002000-7f00b0004000 r-xp 00000000 00:00 0 [vdso]
VmFlags: rd ex mr mw me de sd
"""


class TestChoose(unittest.TestCase):
    def setUp(self):
        self.maps = cw.parse_smaps(SMAPS)

    def pick(self, i, filt=0x33):
        return cw.choose(self.maps[i], filt)

    def test_parse(self):
        self.assertEqual(len(self.maps), 11)
        self.assertEqual(self.maps[4]["rss"], 102400 * 1024)
        self.assertEqual(self.maps[4]["swap"], 1024 * 1024)
        self.assertIn("dd", self.maps[5]["flags"])
        self.assertEqual(self.maps[0]["path"], "/usr/sbin/mysqld")
        self.assertEqual(self.maps[7]["path"], "/dev/zero (deleted)")

    def test_default_filter(self):
        self.assertEqual(self.pick(0)[0], "whole")       # r--p ELF headers: whole (valkey fix)
        self.assertEqual(self.pick(1)[0:3:2], ("skip", "filter"))   # text at offset 0x1000: from the file
        text0 = dict(self.maps[1], off=0)
        self.assertEqual(cw.choose(text0, 0x33)[0:3:2], ("header", "elf-header"))  # one-segment layout
        self.assertEqual(self.pick(2)[2], "file-written")  # RELRO with anonymous pages
        self.assertEqual(self.pick(3)[0], "whole")       # .data
        self.assertEqual(self.pick(4)[0], "pages")       # heap: by pagemap
        self.assertEqual(self.pick(5)[2], "dontdump")    # buffer pool
        self.assertEqual(self.pick(6)[2], "unreadable")  # guard page
        self.assertEqual(self.pick(7)[2], "shared")      # PostgreSQL shared memory (bit 1)
        self.assertEqual(self.pick(8)[2], "filter")      # shared file mapping (bit 3 off)
        self.assertEqual(self.pick(9)[2], "special")     # vvar
        self.assertEqual(self.pick(10)[0], "whole")      # vdso

    def test_filter_bits(self):
        self.assertEqual(self.pick(4, 0x32)[2], "filter")  # no anonymous private
        self.assertEqual(self.pick(7, 0x31)[2], "filter")  # no anonymous shared
        self.assertEqual(self.pick(8, 0x3b)[0], "whole")   # file shared on
        self.assertEqual(self.pick(1, 0x37)[0], "whole")   # file private on
        self.assertEqual(cw.choose(dict(self.maps[1], off=0), 0x23)[0], "skip")  # no ELF header bit

    def test_headers_for_excluded(self):
        self.assertTrue(cw.keep_header(self.maps[8], "filter"))
        self.assertFalse(cw.keep_header(self.maps[5], "dontdump"))
        self.assertFalse(cw.keep_header(self.maps[4], "filter"))

    def test_estimate(self):
        how, n, _ = self.pick(4)
        self.assertEqual(cw.estimate_bytes(self.maps[4], how, n), (102400 + 1024) * 1024)


class TestSynth(unittest.TestCase):
    LINE = "202 0x55d0c0412080 0x80 0x2 0x0 0x0 0x0 0x7f00759fde88 0x7f0076299030".split()

    def test_x86(self):
        r, kind = cw.synth_regs("x86_64", self.LINE, 216)
        self.assertEqual(len(r), 27)
        self.assertEqual(r[16], 0x7f0076299030)   # rip
        self.assertEqual(r[19], 0x7f00759fde88)   # rsp
        self.assertEqual(r[14], 0x55d0c0412080)   # rdi
        self.assertEqual(r[13], 0x80)             # rsi
        self.assertEqual(r[15], 202)              # orig_rax
        self.assertIn("rip", kind)

    def test_arm(self):
        r, kind = cw.synth_regs("aarch64", self.LINE, 272)
        self.assertEqual(len(r), 34)
        self.assertEqual((r[0], r[1], r[8], r[31], r[32]), (0x55d0c0412080, 0x80, 202, 0x7f00759fde88, 0x7f0076299030))

    def test_blocked_not_in_syscall(self):
        r, kind = cw.synth_regs("aarch64", "-1 0x1000 0x2000".split(), 272)
        self.assertEqual((r[31], r[32], r[8]), (0x1000, 0x2000, 0))
        self.assertEqual(kind, "pc, sp")

    def test_running(self):
        r, why = cw.synth_regs("x86_64", ["running"], 216)
        self.assertIsNone(r)
        self.assertIn("running", why)


class TestNote(unittest.TestCase):
    def test_padding(self):
        n = cw.note(b"CORE", 1, b"abcde")
        namesz, descsz, typ = struct.unpack_from("<III", n)
        self.assertEqual((namesz, descsz, typ), (5, 5, 1))
        self.assertEqual(len(n) % 4, 0)
        self.assertEqual(n[12:17], b"CORE\0")
        self.assertEqual(n[20:25], b"abcde")


if __name__ == "__main__":
    unittest.main()
