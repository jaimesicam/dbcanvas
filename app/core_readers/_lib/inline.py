#!/usr/bin/env python3
"""Reference inliner for core readers (the Go loader does the same at build time).

    python3 inline.py app/core_readers/any/process.py > /tmp/process.py

A reader line '# @@LIB@@' is replaced by every generic helper module of _lib/ORDER; a line
'# @@LIB:mysql,mask@@' by the named modules plus their '# requires:' closure. Modules are
emitted in ORDER order, each between '# ---- _lib/<name>.py ----' markers, so the result is a
stand-alone script for plain gdb."""
import os, re, sys

HERE = os.path.dirname(os.path.abspath(__file__))
MARK = re.compile(r"^#\s*@@LIB(?::([A-Za-z0-9_,\s]+))?@@\s*$", re.M)


def read_order(libdir=HERE):
    order = []; engine = set()
    with open(os.path.join(libdir, "ORDER")) as f:
        lines = f.read().splitlines()
    for ln in lines:
        ln = ln.split("#", 1)[0].strip()
        if not ln: continue
        p = ln.split()
        order.append(p[0])
        if len(p) > 1 and p[1] == "engine": engine.add(p[0])
    return order, engine


def requires(name, libdir=HERE):
    with open(os.path.join(libdir, name + ".py")) as f:
        src = f.read()
    m = re.search(r"^#\s*requires:\s*(.*)$", src, re.M)
    if not m: return []
    return [x.strip() for x in m.group(1).split(",") if x.strip() and not x.strip().startswith("(")]


def closure(names, libdir=HERE):
    order, _ = read_order(libdir)
    want = set(); todo = list(names)
    while todo:
        n = todo.pop()
        if n in want: continue
        if n not in order: raise SystemExit("unknown helper module: %s" % n)
        want.add(n); todo.extend(requires(n, libdir))
    return [n for n in order if n in want]


def expand(text, libdir=HERE):
    order, engine = read_order(libdir)

    def rep(m):
        names = [x.strip() for x in m.group(1).split(",") if x.strip()] if m.group(1) else [n for n in order if n not in engine]
        out = []
        for n in closure(names, libdir):
            with open(os.path.join(libdir, n + ".py")) as f:
                body = f.read().rstrip("\n")
            out.append("# ---- _lib/%s.py ----\n%s\n# ---- end _lib/%s.py ----" % (n, body, n))
        return "\n".join(out)
    return MARK.sub(rep, text)


if __name__ == "__main__":
    args = sys.argv[1:]
    out = None
    if "-o" in args:
        i = args.index("-o"); out = args[i + 1]; del args[i:i + 2]
    if len(args) != 1: raise SystemExit(__doc__)
    with open(args[0]) as f:
        s = expand(f.read())
    if out:
        with open(out, "w") as f:
            f.write(s)
    else:
        sys.stdout.write(s)
