# Contract checks for the postgres/, valkey/ and mongodb/ readers (worker D): registry YAML, the
# `# @@LIB@@` marker, the common blocks in sync, and, where gdb and gcc are available, every reader
# run for real on the core of a small C program: each must print exactly one well-formed
# `<<DBCANVAS id>> {json}` line and fail softly (ok:false with a reason) on a core that is not its engine.
import glob, json, os, re, resource, shutil, subprocess, sys, tempfile, unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import d_harness as H

KEYS = {"id", "title", "engine", "products", "needs", "cost", "versions", "after", "view", "script"}
VIEWS = {"overview", "waits", "sessions", "locks", "engine", "cluster", "server", "stack", "time"}


def yamls():
    for eng in H.ENGINES:
        for y in sorted(glob.glob(os.path.join(H.ROOT, eng, "*.yaml"))):
            yield eng, y


def parse_yaml(path):
    """the flat YAML these readers use (key: value, lists in [..], versions as a flow map)"""
    d = {}
    for line in H.readf(path).splitlines():
        if not line.strip() or line.startswith("#"): continue
        k, v = line.split(":", 1)
        d[k.strip()] = v.strip()
    return d


class Contract(unittest.TestCase):
    def test_common_blocks_in_sync(self):
        self.assertEqual(H.sync_common(), [])

    def test_registry(self):
        ids = set()
        for eng, y in yamls():
            d = parse_yaml(y)
            self.assertTrue(set(d) <= KEYS, "%s: unknown keys %s" % (y, set(d) - KEYS))
            rid = d["id"]
            self.assertTrue(rid.startswith(eng + "."), y)
            self.assertNotIn(rid, ids); ids.add(rid)
            self.assertEqual(d["engine"], eng)
            self.assertIn(d["needs"], ("debuginfo", "symbols", "none"))
            self.assertIn(d["cost"], ("seconds", "tens", "minutes"))
            self.assertIn(d["view"], VIEWS)
            script = os.path.join(H.ROOT, eng, d["script"])
            self.assertTrue(os.path.exists(script), script)
            src = H.readf(script)
            self.assertRegex(src, r"(?m)^# @@LIB@@$")
            self.assertIn('RID = "%s"' % rid, src)
            self.assertNotRegex(src, r"(?m)^\s*print\(", "%s prints outside emit()" % script)
            for a in re.findall(r"[\w.]+", d.get("after", "").strip("[]")):
                self.assertTrue(a in ids or any(parse_yaml(y2)["id"] == a for e2, y2 in yamls()), "%s: after %s" % (rid, a))
        self.assertEqual(len([1 for e, y in yamls() if e == "postgres"]), 7)
        self.assertEqual(len([1 for e, y in yamls() if e == "valkey"]), 9)
        self.assertEqual(len([1 for e, y in yamls() if e == "mongodb"]), 7)

    def test_scripts_compile_inlined(self):
        for eng, y in yamls():
            d = parse_yaml(y)
            p = os.path.join(H.ROOT, eng, d["script"])
            compile(H.inline(H.readf(p)), p, "exec")


@unittest.skipUnless(shutil.which("gdb") and shutil.which("gcc"), "gdb and gcc needed")
class RealGdb(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.mkdtemp(prefix="dcore")
        src = os.path.join(cls.dir, "p.c")
        with open(src, "w") as f:
            f.write("#include <signal.h>\n#include <pthread.h>\n#include <unistd.h>\n"
                    "pthread_mutex_t m = PTHREAD_MUTEX_INITIALIZER;\n"
                    "void *t(void *a){ pthread_mutex_lock(&m); return 0; }\n"
                    "int main(){ pthread_t x; pthread_mutex_lock(&m); pthread_create(&x,0,t,0); sleep(1); raise(SIGABRT); return 0; }\n")
        cls.bin = os.path.join(cls.dir, "p")
        subprocess.check_call(["gcc", "-g", "-O0", "-pthread", "-o", cls.bin, src])
        def lim(): resource.setrlimit(resource.RLIMIT_CORE, (resource.RLIM_INFINITY, resource.RLIM_INFINITY))
        subprocess.call([cls.bin], cwd=cls.dir, preexec_fn=lim)
        cores = glob.glob(os.path.join(cls.dir, "core*"))
        if not cores:
            raise unittest.SkipTest("the kernel wrote no core here (core_pattern)")
        cls.core = cores[0]

    def run_reader(self, eng, script, rid):
        p = os.path.join(self.dir, "%s_%s" % (eng, script))
        with open(p, "w") as f:
            f.write(H.inline(H.readf(os.path.join(H.ROOT, eng, script))))
        out = subprocess.run(["gdb", "-q", "-batch", "-nx", "-ex", "set pagination off", "-x", p, self.bin, self.core],
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120).stdout.decode("utf-8", "replace")
        lines = [l for l in out.splitlines() if l.startswith("<<DBCANVAS ")]
        self.assertEqual(len(lines), 1, "%s printed %d envelope lines:\n%s" % (rid, len(lines), out[-2000:]))
        m = re.match(r"<<DBCANVAS (\S+)>> (.*)$", lines[0])
        self.assertEqual(m.group(1), rid)
        env = json.loads(m.group(2))
        sys.path.insert(0, os.path.join(H.ROOT, "_lib", "tests"))
        import check_envelope
        sys.path.pop(0)
        self.assertEqual(check_envelope.validate(env), [], rid)
        self.assertNotIn("Traceback", out)
        return env

    def test_every_reader_soft_fails(self):
        for eng, y in yamls():
            d = parse_yaml(y)
            env = self.run_reader(eng, d["script"], d["id"])
            if not env["ok"]:
                self.assertTrue(env.get("errors"), "%s: ok:false without a reason" % d["id"])

    def test_mongodb_hang_finds_the_mutex_owner(self):
        env = self.run_reader("mongodb", "hang.py", "mongodb.hang")
        self.assertTrue(env["ok"])
        e = [x for x in env["graph"]["edges"] if x["kind"] == "mutex"]
        self.assertEqual(len(e), 1)          # the second thread waits for the main thread, which holds m


if __name__ == "__main__":
    unittest.main()
