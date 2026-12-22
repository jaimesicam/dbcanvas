# Test harness for the postgres/, valkey/ and mongodb/ readers (worker D).
# load_reader("postgres/locks.py") returns the reader as a module, with the shared helpers inlined at
# `# @@LIB@@` by _lib/inline.py (the reference for the Go loader), and without running it: __name__ is not "__main__" and gdb is absent, so only the
# pure functions are exercised. sync_common() keeps each reader's copy of <engine>/_common.py equal
# to the source (run this file with --fix to rewrite the copies).
import glob, os, re, sys, types

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
LABS = "/home/claude/labs/coredump-lab-2026-12-19"
ENGINES = ("postgres", "valkey", "mongodb")


def readf(path, mode="r"):
    with open(path, mode) as f:
        return f.read()


def inline(src):
    """`# @@LIB@@` expanded by _lib/inline.py, the reference for the Go loader"""
    sys.path.insert(0, os.path.join(ROOT, "_lib"))
    try:
        import inline as _inl
    finally:
        sys.path.pop(0)
    return _inl.expand(src)


def load_reader(rel):
    path = os.path.join(ROOT, rel)
    src = inline(readf(path))
    mod = types.ModuleType("reader_" + rel.replace("/", "_").replace(".py", ""))
    mod.__file__ = path
    exec(compile(src, path, "exec"), mod.__dict__)
    return mod


def block_re(engine):
    return re.compile(r"(?ms)^# >>> %s/_common\.py\n.*?^# <<< %s/_common\.py\n" % (engine, engine))


def sync_common(fix=False):
    """[(file, problem)] for readers whose common block differs from <engine>/_common.py"""
    bad = []
    for eng in ENGINES:
        cp = os.path.join(ROOT, eng, "_common.py")
        if not os.path.exists(cp):
            continue
        want = "# >>> %s/_common.py\n%s# <<< %s/_common.py\n" % (eng, readf(cp).rstrip("\n") + "\n", eng)
        for f in sorted(glob.glob(os.path.join(ROOT, eng, "*.py"))):
            if os.path.basename(f).startswith("_"):
                continue
            s = readf(f)
            m = block_re(eng).search(s)
            if not m:
                bad.append((f, "no common block markers"))
                continue
            if m.group(0) != want:
                if fix:
                    s = s[:m.start()] + want + s[m.end():]
                    with open(f, "w") as fh:
                        fh.write(s)
                else:
                    bad.append((f, "common block differs from %s/_common.py" % eng))
    return bad


if __name__ == "__main__":
    probs = sync_common(fix="--fix" in sys.argv)
    for f, p in probs:
        print("%s: %s" % (f, p))
    sys.exit(1 if probs else 0)
