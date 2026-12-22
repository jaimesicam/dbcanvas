# any.fds: fd → file for the whole process. A core holds no file table: the listing comes from
# /proc/PID/fd collected beside the core (DBC_BESIDE); without it this reader says so, and the
# engine readers (mysql.files, …) name the fds from the server's own structures instead.
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -ex 'py DBC_BESIDE="dir"' -x fds.py BINARY CORE
# @@LIB@@


def main(env):
    fds, src = beside_fds()
    if not fds:
        env.field("fds", "absent", src)
        env.section_kv("File descriptors", [("Listing", None, "absent", src + "; the core itself holds no file table")])
        return
    rows = []; kinds = {}
    for fd in sorted(fds):
        k = fd_kind(fds[fd]); kinds[k] = kinds.get(k, 0) + 1
        rows.append({"fd": fd, "kind": k, "target": mask_url(fds[fd])})
    env.field("fds", "read", src)
    env.section_kv("File descriptors", [("Source", src), ("Open", len(fds)),
                                        ("By kind", ", ".join("%s %d" % kv for kv in sorted(kinds.items(), key=lambda kv: -kv[1])))])
    env.section_table("fd → file", [("fd", "fd"), ("kind", "Kind"), ("target", "Target")], rows)
    env.fact("fds", {"count": len(fds), "by_kind": kinds, "source": src})


run_reader("any.fds", main)
