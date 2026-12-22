package main

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

// coreprep_gdb.go — how gdb is run on an analysis client (lab 17.5–17.7):
//
//   - **One gdb per analysis client at a time for readers.** Each gdb with MySQL's debug files
//     used 2.5–5.8 GB; two at once on a small client were each ten times slower and both were
//     killed. coreGDBAcquire is the queue; the readers' runner takes it around every reader gdb.
//     (The interactive session is one more gdb, kept per node by gdbsess.go.)
//   - **A memory cap.** `ulimit -v` (CORE_GDB_VMEM_GB, default 12; 0 = none): a gdb that runs
//     away is stopped alone instead of the kernel's OOM killer choosing among the client, the
//     server and — on a Docker VM shared with other stacks — everything else (MongoDB lab).
//     Batch reader gdbs always have it; the interactive session only when the variable is set
//     (SessionEnv), since a person exploring a large core should not be cut off by a default.
//   - **The index cache on, in a persistent directory**, so the second gdb on a build starts in
//     seconds instead of re-indexing (MongoDB: 2.5 s cold, 0.5 s warm on the thin file).
//   - **Symbols only on request**: debug-file-directory /nonexistent. The default for MongoDB,
//     and the mode when the debug packages could not be installed; stacks then come from the
//     binary's own symbol table, which was 0.9 s against minutes with the debug files.

const (
	coreGDBVMemEnv  = "CORE_GDB_VMEM_GB"
	coreGDBVMemDef  = 12
	coreGDBIndexDir = corePrepCacheDir + "/gdb-index"
	// coreGDBNoDebugDir is a directory that does not exist: gdb then finds no separate debug file.
	coreGDBNoDebugDir = "/nonexistent"
)

// coreGDBOpts is how one gdb on one core is started.
type coreGDBOpts struct {
	SymbolsOnly bool
	DebugDir    string // "" = /usr/lib/debug
	TypeDonor   string // Valkey: the donor binary, exported as VALKEY_TYPES / DBC_TYPE_DONOR
	FactsPath   string // core-facts.json on the client, as $dbc_core_facts
	VMemGB      int    // 0 = coreGDBVMemGB()
}

// coreGDBVMemGB is the configured cap, in GB; 0 means no cap.
func coreGDBVMemGB() int {
	v := strings.TrimSpace(envOr(coreGDBVMemEnv, ""))
	if v == "" {
		return coreGDBVMemDef
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return coreGDBVMemDef
	}
	return n
}

// debugDir is the debug-file-directory gdb gets.
func (o coreGDBOpts) debugDir() string {
	switch {
	case o.SymbolsOnly:
		return coreGDBNoDebugDir
	case o.DebugDir != "":
		return o.DebugDir
	}
	return "/usr/lib/debug"
}

// vmemKB is the `ulimit -v` value, or "" for none.
func (o coreGDBOpts) vmemKB() string {
	gb := o.VMemGB
	if gb == 0 {
		gb = coreGDBVMemGB()
	}
	if gb <= 0 {
		return ""
	}
	return strconv.Itoa(gb * 1024 * 1024)
}

// InitArgs are the -iex settings that must apply before the program and core load, in order.
// "set index-cache enabled on" is gdb 12+; older gdbs know "set index-cache on" and print an
// error for the other spelling, which does no harm, so both are sent.
func (o coreGDBOpts) InitArgs() []string {
	args := []string{
		"-iex", "set auto-load off",
		"-iex", "set debuginfod enabled off",
		"-iex", "set index-cache directory " + coreGDBIndexDir,
		"-iex", "set index-cache enabled on",
		"-iex", "set debug-file-directory " + o.debugDir(),
	}
	if o.FactsPath != "" {
		args = append(args, "-iex", "set $dbc_core_facts = \""+o.FactsPath+"\"")
	}
	return args
}

// Env is the environment a gdb process gets (the readers read the donor from it).
func (o coreGDBOpts) Env() []string {
	env := []string{"DBC_GDB_DEBUGDIR=" + o.debugDir(), "DBC_GDB_VMEM_KB=" + o.vmemKB()}
	if o.TypeDonor != "" {
		env = append(env, "VALKEY_TYPES="+o.TypeDonor, "DBC_TYPE_DONOR="+o.TypeDonor)
	}
	if o.FactsPath != "" {
		env = append(env, "DBC_CORE_FACTS="+o.FactsPath)
	}
	if o.SymbolsOnly {
		env = append(env, "DBC_SYMBOLS_ONLY=1")
	}
	return env
}

// SessionEnv is Env for the interactive session: the memory cap only when CORE_GDB_VMEM_GB is
// set explicitly (or VMemGB is), none by default.
func (o coreGDBOpts) SessionEnv() []string {
	env := o.Env()
	if o.VMemGB != 0 || strings.TrimSpace(envOr(coreGDBVMemEnv, "")) != "" {
		return env
	}
	for i, e := range env {
		if strings.HasPrefix(e, "DBC_GDB_VMEM_KB=") {
			env[i] = "DBC_GDB_VMEM_KB="
		}
	}
	return env
}

// coreGDBShellPrefix is the shell that goes before `exec gdb …`: the memory cap and the cache
// directory. It reads DBC_GDB_VMEM_KB from Env so the cap is one value in one place.
const coreGDBShellPrefix = `mkdir -p ` + coreGDBIndexDir + ` 2>/dev/null
[ -n "${DBC_GDB_VMEM_KB:-}" ] && ulimit -v "$DBC_GDB_VMEM_KB" 2>/dev/null
`

// BatchCommand is the full shell command for one reader in batch mode on this client:
// the cap, the settings, the script, the binary and the core. Arguments are shell-quoted.
func (o coreGDBOpts) BatchCommand(script, binary, core string, extra ...string) string {
	var b strings.Builder
	b.WriteString(coreGDBShellPrefix)
	b.WriteString("exec gdb -q -batch -nx")
	for _, a := range o.InitArgs() {
		b.WriteString(" " + gdbShellArg(a))
	}
	for _, a := range []string{"-ex", "set pagination off", "-ex", "set print object off"} {
		b.WriteString(" " + gdbShellArg(a))
	}
	for _, a := range extra {
		b.WriteString(" " + gdbShellArg(a))
	}
	b.WriteString(" -x " + gdbShellArg(script) + " " + gdbShellArg(binary) + " " + gdbShellArg(core) + "\n")
	return b.String()
}

// coreGDBSlots holds one slot per analysis client (container id).
var coreGDBSlots sync.Map // cid -> chan struct{}

// coreGDBAcquire waits for the client's gdb slot and returns its release. It returns the
// context's error when the wait is abandoned.
func coreGDBAcquire(ctx context.Context, cid string) (func(), error) {
	v, _ := coreGDBSlots.LoadOrStore(cid, make(chan struct{}, 1))
	ch := v.(chan struct{})
	select {
	case ch <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-ch }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
