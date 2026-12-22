#!/usr/bin/env python3
"""Check reader output against CONTRACT.md: python3 check_envelope.py FILE… (each a raw gdb
output with one '<<DBCANVAS id>> json' line, or the JSON itself). validate(d) → [problems]."""
import json, re, sys

NODE_PREFIX = ("thread:", "session:", "trx:", "op:", "backend:", "client:", "file:", "peer:", "disk:", "obj:")
NODE_KINDS = {"thread", "session", "trx", "op", "backend", "client", "file", "peer", "disk", "object"}
EDGE_KINDS = {"disk", "syscall", "latch", "mutex", "rwlock", "condvar", "group commit", "commit order", "row lock",
              "metadata lock", "table lock", "user lock", "lock", "lwlock", "replication", "write concern", "network",
              "client", "flow control", "cluster", "holds"}
STATES = {"read", "inferred", "absent"}
TS = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$")


def validate(d):
    p = []
    for k in ("reader", "v", "ok", "took_ms", "sections"):
        if k not in d: p.append("missing %s" % k)
    for s in d.get("sections", []):
        if s.get("kind") == "table":
            keys = [c["key"] for c in s["columns"]]
            for r in s["rows"]:
                extra = set(r) - set(keys)
                if extra and not set(keys) & set(r): p.append("table %r: row keys %s match no column" % (s["title"], sorted(extra)[:3]))
        elif s.get("kind") == "kv":
            for i in s["items"]:
                if i.get("state") not in STATES: p.append("kv %r: bad state %r" % (s["title"], i.get("state")))
                if "label" not in i or "value" not in i: p.append("kv %r: item without label/value" % s["title"])
        elif s.get("kind") != "text":
            p.append("section %r: bad kind %r" % (s.get("title"), s.get("kind")))
    for n, f in d.get("fields", {}).items():
        if f.get("state") not in STATES: p.append("field %s: bad state" % n)
    g = d.get("graph") or {}
    ids = set()
    for n in g.get("nodes", []):
        ids.add(n["id"])
        if not n["id"].startswith(NODE_PREFIX): p.append("node %s: bad id prefix" % n["id"])
        if n.get("kind") not in NODE_KINDS: p.append("node %s: bad kind %r" % (n["id"], n.get("kind")))
    waited = set()
    for e in g.get("edges", []):
        if e.get("kind") not in EDGE_KINDS: p.append("edge kind %r" % e.get("kind"))
        for k in ("from", "to", "kind", "object", "since_s", "evidence"):
            if k not in e: p.append("edge without %s" % k)
        if e.get("since_s") is not None and not isinstance(e["since_s"], (int, float)): p.append("since_s not a number")
        if e.get("kind") != "holds": waited.add(e["to"])
        for k in ("from", "to"):
            if e.get(k) not in ids: p.append("edge %s %s not among this reader's nodes" % (k, e.get(k)))
    for e in g.get("edges", []):
        if e.get("kind") == "holds" and e["to"] not in waited:
            p.append("holds edge to %s with no waiter edge in this reader" % e["to"])
    for t in d.get("time", []):
        if t.get("bound") not in ("lower", "upper", "point") or not TS.match(t.get("ts", "")): p.append("bad time %r" % t)
    return p


def load(path):
    s = open(path).read()
    for ln in s.splitlines():
        if ln.startswith("<<DBCANVAS "):
            return json.loads(ln.split(">> ", 1)[1])
    return json.loads(s)


if __name__ == "__main__":
    bad = 0
    for f in sys.argv[1:]:
        d = load(f); pr = validate(d)
        print("%-28s %s %s" % (d.get("reader"), "ok" if d.get("ok") else "ok:false", "valid" if not pr else "PROBLEMS: " + "; ".join(pr[:6])))
        bad += bool(pr)
    sys.exit(1 if bad else 0)
