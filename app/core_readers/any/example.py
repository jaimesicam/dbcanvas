# any.example - test fixture for DBCanvas's reader runner; counts the core's threads.
# Stand-alone: gdb -q -batch -nx -ex 'set pagination off' -x example.py BINARY CORE
# Machine mode prints one line: <<DBCANVAS any.example>> {json}; text mode: -ex 'py DBC_TEXT=1'.
import json
import time

import gdb


def _example_main():
    t0 = time.time()
    env = {"reader": "any.example", "v": 1, "ok": True, "sections": [], "fields": {},
           "notes": [], "errors": []}
    try:
        threads = gdb.selected_inferior().threads()
        env["sections"].append({"title": "Threads", "kind": "kv", "items": [
            {"label": "Threads in the core", "value": str(len(threads)), "state": "read"}]})
        env["facts"] = {"threads": len(threads)}
        env["fields"]["threads"] = {"state": "read"}
    except Exception as e:  # noqa: BLE001 - a reader reports, never raises
        env["ok"] = False
        env["errors"].append("threads: %s" % e)
    beside = globals().get("DBC_BESIDE")
    if beside:
        env["notes"].append("files beside the core: %s" % beside)
    env["took_ms"] = int((time.time() - t0) * 1000)
    if globals().get("DBC_TEXT"):
        for s in env["sections"]:
            print(s["title"])
            for it in s.get("items", []):
                print("  %-24s %s" % (it["label"], it["value"]))
        for e in env["errors"]:
            print("error: " + e)
    else:
        print("<<DBCANVAS any.example>> " + json.dumps(env, separators=(",", ":")))


_example_main()
