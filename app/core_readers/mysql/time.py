# mysql.time: bounds of the core's "now", per clock. A core has no clock: upper bounds are the
# absolute deadlines still pending in sleeping threads (futex WAIT_BITSET, clock_nanosleep
# TIMER_ABSTIME); lower bounds are the newest stamps the server wrote: the newest error-log event
# (log_sink_pfs_latest_timestamp, readable even where the ring pointer is optimized out), the
# newest session start (THD::start_time), log_sys flush/checkpoint times, server_start_time; on
# the steady clock, sync cells' and AIO slots' reservation_time. Steady → wall only through the
# bounded offset (clock_offset): never by pairing one deadline of each clock.
# Lab (Percona Server 8.4.13 aarch64, crash core): wall now in [10:33:58.29, 10:34:29.25]; the
# offset's lower end 0.45 s from the truth.
# Run by hand: gdb -q -batch -nx -ex 'set pagination off' -x time.py /usr/sbin/mysqld CORE
# @@LIB:mysql@@


def main(env):
    mach, thr = core_threads()
    mono, real = deadlines(mach, thr)
    wall = []; steady = []; info = []

    def add(lst, v, name):
        if v and v > 0: lst.append((v, name))

    for name, expr, scale in (("server_start_time", "server_start_time", 1.0),
                              ("newest error-log event (log_sink_pfs_latest_timestamp)", "log_sink_pfs_latest_timestamp", 1e-6)):
        try:
            v, how = static_var(expr)
            x = atomic_int(v) * scale
            if x > 1e9: (info if expr == "server_start_time" else wall).append((x, name))
        except Exception as ex:
            env.field(expr, "absent", dbc_errtext(ex))
    with env.guard("log_sys times"):
        lg = ev("log_sys").dereference()
        for f in ("last_checkpoint_time", "last_flush_start_time", "last_flush_end_time"):
            try:
                x = chrono_count(fld(lg, f)) / 1e9
            except Exception:
                continue
            if x <= 0: continue   # never set
            # Log_clock is system_clock on 8.0.30+ (wall); older builds used steady_clock
            (wall if x > 1e9 else steady).append((x, "log_sys->" + f))
    with env.guard("sessions"):
        rows = [r for r in mysql_sessions() if r.get("start")]
        for r in sorted(rows, key=lambda r: -r["start"])[:3]:
            wall.append((r["start"], "THD::start_time of session %d (%s)" % (r["id"], r.get("command", ""))))
    with env.guard("sync array"):
        pmap, K, phow = pthread_map(mach, thr)
        cells, totals = sync_cells(pmap)
        for c in cells:
            if c.get("since"): steady.append((c["since"], "sync cell reservation_time (LWP %s at %s:%d)" % (c["lwp"], c["file"], c["line"])))
    wl = max([v for v, n in wall] + [0]) or None
    wu = real[0][0] if real else None
    sl = max([v for v, n in steady] + [0]) or None
    su = mono[0][0] if mono else None
    lo, hi = clock_offset(wl, wu, sl, su)
    # ---- time entries for the verdict
    for v, n in sorted(wall, reverse=True)[:3]:
        env.time("lower", v, n)
    if wu: env.time("upper", wu, "earliest pending CLOCK_REALTIME deadline (LWP %d, %s)" % (real[0][1], real[0][2]))
    if su and hi is not None and (wu is None or su + hi < wu):
        env.time("upper", su + hi, "earliest pending CLOCK_MONOTONIC deadline (LWP %d) + the upper bound of the wall−steady offset" % mono[0][1])
    rows = []
    for v, n in sorted(wall, reverse=True)[:8]: rows.append({"bound": "lower", "clock": "wall", "value": iso_ms(v), "source": n})
    for v, n in sorted(steady, reverse=True)[:6]: rows.append({"bound": "lower", "clock": "steady", "value": "%.3f" % v, "source": n})
    for v, l, w in real[:4]: rows.append({"bound": "upper", "clock": "wall", "value": iso_ms(v), "source": "LWP %d %s" % (l, w)})
    for v, l, w in mono[:4]: rows.append({"bound": "upper", "clock": "steady", "value": "%.3f" % v, "source": "LWP %d %s" % (l, w)})
    for v, n in info: rows.append({"bound": "-", "clock": "wall", "value": iso_ms(v), "source": n})
    env.section_table("Bounds of now", [("bound", "Bound"), ("clock", "Clock"), ("value", "Value"), ("source", "Source")], rows)
    kv = [("Wall-clock now", "[%s, %s]" % (iso_ms(wl) if wl else "?", iso_ms(wu) if wu else "?"), "inferred" if (wl or wu) else "absent",
           "newest wall stamp … earliest pending realtime deadline"),
          ("Steady (CLOCK_MONOTONIC) now", "[%s, %s]" % ("%.3f" % sl if sl else "?", "%.3f" % su if su else "?"), "inferred" if (sl or su) else "absent",
           "newest steady stamp … earliest pending monotonic deadline"),
          ("Wall − steady offset", "[%s, %s]" % ("%.3f" % lo if lo is not None else "?", "%.3f" % hi if hi is not None else "?"),
           "inferred" if (lo is not None or hi is not None) else "absent", "best estimate: the lower end")]
    if wl and wu: kv.append(("Uncertainty of now", "%.1f s" % (wu - wl)))
    if info: kv.append(("Server started", iso_ms(info[0][0])))
    env.section_kv("Now", kv)
    env.fact("clock", {"wall_lower": wl, "wall_upper": wu, "steady_lower": sl, "steady_upper": su,
                       "wall_minus_steady": [lo, hi], "server_start": info[0][0] if info else None})
    if not wall and not steady and not real and not mono:
        env.ok = False; env.error("no timestamp and no pending deadline found")


run_reader("mysql.time", main)
