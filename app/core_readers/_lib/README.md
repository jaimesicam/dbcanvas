# Core reader helpers (`app/core_readers/_lib`)

Shared Python for every core reader. A reader never imports these: the loader inlines them
where the reader has a marker line, so the served script runs with plain gdb anywhere.

## Inlining

| Marker in a reader | Inlined |
|---|---|
| `# @@LIB@@` | every module of `ORDER` not marked `engine` (base, elfcore, syscalls, tls, stacks, mask, beside) |
| `# @@LIB:mysql,beside@@` | the named modules plus what their `# requires:` lines name, transitively |

Modules are emitted in `ORDER` order, each between `# ---- _lib/<name>.py ----` and
`# ---- end _lib/<name>.py ----`. All modules share one namespace (no imports between them).
`inline.py` is the reference implementation (the Go loader must produce the same text):

    python3 app/core_readers/_lib/inline.py app/core_readers/any/process.py -o /tmp/process.py
    gdb -q -batch -nx -ex 'set pagination off' -x /tmp/process.py BINARY CORE

## Run flags

Set with `-ex 'py NAME=value'` before `-x` (a global in gdb's `__main__`) or as environment
variables (`dbc_flag(name)` reads both).

| Flag | Effect |
|---|---|
| `DBC_TEXT=1` | print a text report for people instead of the `<<DBCANVAS id>> json` line |
| `DBC_BESIDE=dir` | directory of files collected beside the core (below) |
| `DBC_RAW=1` | no masking (the kit's `--raw`) |
| `DBC_SECRETS=1` | set by DBCanvas: masked values carry a ref, and a `<<DBCANVAS-SECRETS id>>` line with their values comes before the envelope. No effect with `DBC_TEXT` |
| `DBC_CORE_FACTS=file` | the core facts (JSON) of the analysis client's core check |
| `DBC_UNWIND=gdb` | unwind stacks with gdb's own unwinder in this session (uses debuginfo) instead of a child gdb without debug information |
| `DBC_UNWIND_TIMEOUT=300` | seconds for the child gdb |

## Per-core cache

`dbc_cache()` returns a dict kept in `__main__._DBC_CACHE`, keyed by core path + size + mtime.
Readers `source`d one after another in the same gdb share it (stacks, core notes, sessions,
fd map, symbol lookups are computed once); re-inlining the helpers does not reset it. A
stand-alone run computes what it needs.

## API

### base

| Name | What |
|---|---|
| `Env(rid)` | the envelope. `.section_table(title, columns, rows)` (columns: `(key, label)`, dict or str), `.section_kv(title, items)` (items: `(label, value[, state[, why]])` or dicts; `value None` → absent), `.text(title, text)`, `.field(name, state, why)`, `.node(id, kind, label, sub=, lwp=, doing=, **extra)` (merged by id), `.edge(from, to, kind, object, since_s, evidence=rid, **extra)` (deduplicated by from/to/kind), `.holds(holder, obj, object)`, `.fact(key, value)`, `.time(bound, ts, source, inferred=False)` (ts: epoch float or RFC3339; `inferred`: worked out, not read as a wall-clock time), `.note(s)`, `.error(s)`, `.guard(what, field=None)` (context manager: records `what: error`, marks the field absent, goes on), `.ok`, `.to_dict()` |
| `emit(env)` | one `<<DBCANVAS id>> {json}` line in ASCII (with `DBC_SECRETS`, the secrets line first), or the text report when `DBC_TEXT` |
| `run_reader(rid, main)` | `Env` + `main(env)` + `emit`, even when `main` raises (then `errors` says so; `ok:false` only when nothing was produced) |
| `render_text(d)` | the text report of an envelope dict |
| `fld(val, *names)` / `fldn(val, *names)` | a field by the first name present (fallback names: `fld(thd, "m_thread_id", "thread_id")`), through base classes and anonymous unions/structs; `val` may be a struct, reference or pointer; read at its cached offset, so a THD is never materialised. `fldn` also returns the name used |
| `fld_int(val, *names, default=…)` | int of a field, atomics unwrapped |
| `field_path(type, name)` | `(offset, type)` of a field (bitfields: `(offset, type, bitpos, bitsize)`) |
| `atomic_enum_text(v)` | an enum, possibly inside `std::atomic`, by its enumerator name, else the number |
| `atomic_int(v)` / `atomic_ptr(v)` | `std::atomic<T>` (libstdc++ `_M_i`/`_M_base`/`_M_b._M_p`, libc++ `__a_`), `std::thread::id` (`_M_thread`), ints, enums, pointers; an unknown wrapper is read raw by its size |
| `chrono_count(v)` / `chrono_seconds(v, scale=1e-9)` | ticks of `std::chrono::duration` / `time_point` (`__d.__r`, `__r`, libc++ `__d_.__rep_`), else the raw int64 |
| `timespec_seconds(v)` | `timespec` / `timeval` → float |
| `cstr(val, max)` | C string from an int address, `char*` or `char[]`; reads up to page boundaries (strings at the end of a mapping); `''` for NULL, `'?'` unreadable |
| `read_cstr(read, addr, max)` | the same over any `read(addr, n)` |
| `stdstr(v)` | `std::string` without calling into the inferior |
| `sym(addr)` | nearest symbol (`info symbol`), works from the ELF symbol table alone |
| `sym_addr(name, objfile=None)` | runtime address of a static from the ELF `.symtab`/`.dynsym` of the debug file or binary, matching `name`, `_ZL<n>name`, `_ZN…E` and `.lto_priv.N`/`.N` suffixes; string-table tail merging handled; load bias from `.text` (`info files`). For statics gdb reports "optimized out" or does not resolve without debuginfo |
| `static_var(name, type_name=None)` | `(value, how)`: by name, else `sym_addr` + the type from debug info |
| `ev`, `rd`, `u64`, `i64`, `u32`, `i32`, `s32`, `s64`, `readable`, `as_int` | basic reads |
| `core_path()`, `program_path()`, `core_key()` | the open core and program |
| `writer_at()` | epoch seconds at which the DBCanvas core writer stopped the process (from the core facts, else the writer's note), or `None` |
| `dbc_flag(name, default)`, `dbc_truthy(v)` | run flags |
| `Timer`, `iso_ms(ts)` | timing (`with Timer() as t: …; t.ms`), RFC3339 with ms |
| `elf_sections(f)`, `symtab_find(f, names)`, `mangled_candidates(name)` | the pure ELF parts of `sym_addr` |

### elfcore (needs: none)

| Name | What |
|---|---|
| `core_info()` | `parse_core()` of the open core, cached: `machine`, `arch`, `threads {lwp: {lwp, sig, pc, sp, nr, args[6], tls, synth, regs, siginfo?}}`, `thread_order` (note order: a kernel core lists the signalled thread first), `prpsinfo`, `siginfo`, `auxv`, `auxv_raw`, `files` (NT_FILE), `loads` (PT_LOAD), `dbcanvas` (the core writer's note, or `None`) |
| `core_threads()` | `(machine, threads)` |
| `thread_pointers()` | `{lwp: tp}`: x86-64 `fs_base` from NT_PRSTATUS, arm64 `tpidr_el0` from NT_ARM_TLS |
| `parse_core(f)`, `decode_prstatus`, `decode_prpsinfo`, `decode_siginfo`, `decode_auxv`, `decode_nt_file`, `iter_notes` | pure parsers |
| `argv_from_stack(read, execfn, auxv_raw)` | `(argv, envp)` from the initial stack: the auxv bytes are found below the strings `AT_EXECFN` points into |
| `sig_name(no)`, `si_code_name(signo, code)`, `EM_X86_64`, `EM_AARCH64`, `X64_REGS`, `FAULT_SIGNALS` | |

`synth` marks an arm64 thread written by a no-stop core writer from `/proc/PID/task/TID/syscall`
(only x0..x8, sp, pc set): its x0 is exact.

### syscalls

| Name | What |
|---|---|
| `syscall_state(mach, pc, read=rd)` | `''` user code, `'in'` (pc after `syscall`/`svc`: blocked, or just returned), `'restart'` (pc on it: interrupted, arguments intact) |
| `decode_syscall(mach, t, state, read=rd)` | `name, kind (disk/rw/net/poll/sleep/aio/child/futex/other), fd, fd_reliable, caveat, args, args_text, len, offset, path (openat), futex{uaddr, op, op_name, clock, timeout_abs}, deadline, poll_fds` |
| `thread_syscall(lwp=None, t=None)` | the above for a thread of the open core, `None` in user code |
| `first_arg_reliable(mach, state, synth)` | **arm64 crash-core caveat**: x0 is both the first argument and the return value and `orig_x0` is not saved; with pc past the `svc` of a kernel core the fd/futex address is lost (x1..x5 survive). x86-64: `rdi` survives, `orig_rax` keeps the number |
| `deadlines(mach, threads, read=rd)` | `(monotonic, realtime)` lists of `(t, lwp, what)`: pending absolute deadlines (futex `WAIT_BITSET`, `clock_nanosleep(TIMER_ABSTIME)`), each an upper bound of "now" |
| `clock_offset(wall_lower, wall_upper, steady_lower, steady_upper)` | bounds of wall − monotonic (never pair one deadline of each clock) |
| `sysname`, `call_kind`, `SYS_X64`, `SYS_ARM64`, `FD_ARG0`, `DISK_CALLS`, `RW_CALLS`, … | tables |

### tls

| Name | What |
|---|---|
| `pthread_map(mach=None, thr=None, read=rd)` | `({pthread_t: lwp}, K, how)`: x86-64 `pthread_t = fs_base`; arm64 `pthread_t = tpidr_el0 − K`, K found by locating each LWP in `struct pthread` (tid at +0xd0) below the thread pointer (0x7c0 on glibc 2.34) |
| `tls_slot_scan(mach, thr, values, read=rd)` | `({lwp: value}, offset, count)`: the thread-local slot holding one of `values` (e.g. every THD), same distance from the thread pointer in every thread (arm64 above tp, x86-64 below) |
| `tls_slot_read(mach, thr, offset)` | the slot of every thread |
| `tls_offset_from_gdb(var)` | gdb's TLS-block offset (not the tp distance: shown for comparison) |

### stacks

| Name | What |
|---|---|
| `all_stacks(maxf=64)` | `({lwp: [[function, library or None for the program, pc], …]}, how)`, innermost first, cached. A child gdb (`/proc/self/exe`) with `set debug-file-directory /nonexistent`, `debuginfod off`, this session's `sysroot` and `solib-search-path`; gdb's own unwinder when `DBC_UNWIND=gdb` or the child fails |
| `frame_names(frames)`, `top_own_frame(frames)`, `has_frame(names, pattern, top=None)` | |
| `thread_state(names, sc)` | running, mutex, rwlock, condition, semaphore, futex, read, write, fsync, open, network, poll, sleep, aio, child-wait, signal-wait, syscall |
| `frame_edges(names_by_lwp)` | `[(from lwp, to lwp, kind, object)]`: waits only the stacks show (the InnoDB redo log writer and flusher, binary log group commit) |

### mask

`mask(key, value)` → `"******** (set, N bytes)"` when the key looks like a secret
(`"******** (set, N bytes, ref sN)"` with `DBC_SECRETS`); `masked(value, label=None)` always;
`mask_argv(argv)` (`--password=x`, `--requirepass x`, `-pSECRET` but not `-p3306`, URLs with
`user:pass@`), `mask_env(["K=V"])`, `mask_url(s)`, `mask_sql(text)` (IDENTIFIED BY, PASSWORD(),
SOURCE_/MASTER_PASSWORD=, SET PASSWORD, ALTER/CREATE USER|ROLE … PASSWORD, `password=` in
conninfo, AUTH), `is_secret_key(key)`. All off with `DBC_RAW=1`.

### beside (files collected beside the core)

`beside_fds()` → `({fd: target}, source)` or `(None, why)`; `beside_task_syscalls()` →
`({tid: {nr, args, sp, pc} | {running}}, source)`; `fd_kind(target)` (file, socket, pipe, anon,
deleted-file, device); `parse_fd_listing(text)`, `parse_task_syscall(text)`; `beside_killed_by(pid)` (who sent the
signal, from a Valkey crash report in `journal.txt`, `error.log` or `valkey.log`);
`beside_taken_by()` (the record of a core DBCanvas took, `taken-by.txt`);
`systemd_core_time(name)` (pid and time from a systemd-coredump file name).
Accepted under `DBC_BESIDE`:

| What | Names tried, in order |
|---|---|
| `/proc/PID/fd` | directory of symlinks `proc/fd/` or `fd/`; text `proc/fd.txt`, `proc-fd.txt`, `proc_fd.txt`, `fd.txt`, `fd.list`, `proc/fd.list` (`ls -l` output, `N -> target` or `N target` lines); else a `### /proc/PID/fd` section of any `*.txt`/`*.log` |
| `/proc/PID/task/*/syscall` | `proc/task-syscall.txt`, `task-syscall.txt`, `task_syscall.txt`, `proc-task-syscall.txt`, `syscall.txt`: lines `TID <content of the syscall file>`; else a `### /proc/PID/task/*/syscall` section |

### mysql (engine module: `# @@LIB:mysql@@`)

`mysql_thds()`, `mysql_sessions()` (id, thd, command, query masked, start, state, user, host, fd,
peer), `mysql_thread_map()` (lwp_thd, offset, pmap…), `mysql_fdmap()` (fds, paths, fil_nodes,
redo, qlogs, notes), `recover_fd_by_frame(names, sc, fdm)`, `sync_cells(pmap)`,
`latch_info(cell, pmap)`, `rw_state(lock_word)`, `mysql_mutex_names()`, `stdvec`, `umap_nodes`,
`lex_str`, `thd_ptr`.

## Graph conventions used by these readers

- A thread blocked on a file: edge `disk` from `thread:<lwp>` to `obj:fd <n>` (kind `file`, label
  the path when known). Every reader uses that id for an fd, so any.syscalls and mysql.files
  make the same edge and name the same node. A path without an fd (openat, an fd recovered
  only as a path) uses `file:<path>`.
- A writer blocked on a pipe/device/unknown fd: edge `syscall` to `obj:fd <n>`. Reads on
  pipes/sockets make no edge (usually idle).
- pthread locks: `obj:mutex 0x<addr>` / `obj:rwlock 0x<addr>`; InnoDB latches:
  `obj:latch <name> 0x<addr>`; holders by `holds` edges.
- `since_s` is a lower bound when known; `since_s_max` (extra key) the upper bound.

## Tests

    python3 app/core_readers/_lib/tests/test_helpers.py          # pure helpers, no gdb
    python3 app/core_readers/_lib/tests/check_envelope.py OUT…   # a reader's output against the contract
