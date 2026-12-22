package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// corereaders_run.go — running readers on a core, and keeping what they said.
//
// A reader's script is written onto the analysis node and run in a batch gdb on exactly that core
// (corereaders_batch.go), never in the interactive session; its one tagged line is picked out of
// gdb's output. One gdb runs at a time per core (and per client); the rest wait in a queue (state
// "queued"). Each has a budget from its declared cost, counted from its own start, and can be
// cancelled.
//
// Results are kept twice: on the node beside the core (`<core>.readers/<rid>.json`, falling back
// to /var/tmp when the core directory is read-only), and on the host under the data directory,
// keyed by core id and build id, so a reopened core shows its results at once, with no gdb.

// coreID names one core on one analysis node: "<stackId>~<nodeId>~<core file name>".
type coreID struct {
	StackID int64
	NodeID  string
	Core    string
}

func (c coreID) String() string { return fmt.Sprintf("%d~%s~%s", c.StackID, c.NodeID, c.Core) }

// parseCoreID takes "<stackId>~<nodeId>~<core>" (the id GET /api/gdb/cores gives) or
// "<stackId>:<nodeId>:<core>" (the page's fallback key).
func parseCoreID(s string) (coreID, error) {
	sep := "~"
	if !strings.Contains(s, "~") {
		sep = ":"
	}
	parts := strings.SplitN(s, sep, 3)
	if len(parts) != 3 {
		return coreID{}, fmt.Errorf("a core is named <stackId>~<nodeId>~<core file> or <stackId>:<nodeId>:<core file>")
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		return coreID{}, fmt.Errorf("invalid stack id in core %q", s)
	}
	if parts[1] == "" {
		return coreID{}, fmt.Errorf("no node in core %q", s)
	}
	if err := gdbSafeCoreName(parts[2]); err != nil {
		return coreID{}, err
	}
	return coreID{StackID: id, NodeID: parts[1], Core: parts[2]}, nil
}

// coreRun is one reader's state on one core.
type coreRun struct {
	State  string          `json:"state"` // idle | queued | running | done | failed | off (needs types it lacks)
	Error  string          `json:"error,omitempty"`
	TookMs int64           `json:"took_ms,omitempty"`
	At     *time.Time      `json:"at,omitempty"` // when the result was produced
	Raw    json.RawMessage `json:"envelope,omitempty"`

	env    *coreEnvelope
	cancel context.CancelFunc
	why    string // why it was cancelled
}

// coreRunner runs a reader and returns gdb's console output. Swapped in tests.
type coreRunner func(ctx context.Context, rd *coreReader, vars map[string]string) (string, error)

// coreRunState is everything known about the readers of one core.
type coreRunState struct {
	mu      sync.Mutex
	id      coreID
	buildID string
	runs    map[string]*coreRun
	queue   []string
	vars    map[string]map[string]string // per queued reader
	working bool
	loaded  bool // the node's stored results have been looked for
	run     coreRunner
	many    coreManyRunner                                 // when set, readers run in batch gdbs (corereaders_batch.go)
	solo    map[string]bool                                // readers to run alone next time (their batch ended before them)
	pyRetry map[string]bool                                // readers re-run once because gdb's Python did not start
	store   func(rid string, raw json.RawMessage)          // writes the node copy; nil in tests
	secrets func(rid string, vals map[string]coreSecretIn) // keeps a run's masked values for Reveal (corereaders_secrets.go)
	idle    func()                                         // called when the queue drains
}

var coreRunStates sync.Map // coreID.String() -> *coreRunState

// coreReaderCacheDir is the host cache root. A var so tests can move it.
var coreReaderCacheDir = func() string {
	return filepath.Join(filepath.Dir(envOr("DB_PATH", "dbcanvas.db")), "core-readers")
}

var coreUnsafePath = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (cs *coreRunState) cacheDir() string {
	b := cs.buildID
	if b == "" {
		b = "nobuild"
	}
	return filepath.Join(coreReaderCacheDir(), coreUnsafePath.ReplaceAllString(cs.id.String(), "_")+"@"+coreUnsafePath.ReplaceAllString(b, "_"))
}

// coreStateFor returns the state for a core, loading the host cache the first time.
func coreStateFor(id coreID, buildID string) *coreRunState {
	key := id.String() + "@" + buildID
	if v, ok := coreRunStates.Load(key); ok {
		return v.(*coreRunState)
	}
	cs := &coreRunState{id: id, buildID: buildID, runs: map[string]*coreRun{}, vars: map[string]map[string]string{}}
	cs.loadCache()
	v, _ := coreRunStates.LoadOrStore(key, cs)
	return v.(*coreRunState)
}

type coreCacheRecord struct {
	Reader   string          `json:"reader"`
	State    string          `json:"state"`
	Error    string          `json:"error,omitempty"`
	TookMs   int64           `json:"took_ms"`
	At       time.Time       `json:"at"`
	Core     string          `json:"core"`
	BuildID  string          `json:"buildId"`
	Envelope json.RawMessage `json:"envelope"`
}

func (cs *coreRunState) loadCache() {
	ents, err := os.ReadDir(cs.cacheDir())
	if err != nil {
		return
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(cs.cacheDir(), e.Name()))
		if err != nil {
			continue
		}
		var rec coreCacheRecord
		if json.Unmarshal(b, &rec) != nil || rec.Reader == "" {
			continue
		}
		cs.adopt(rec.Reader, rec.Envelope, rec.At, false, false)
	}
}

// adopt records an envelope as a reader's result. Caller holds no lock, or holds cs.mu when
// locked is true.
func (cs *coreRunState) adopt(rid string, raw json.RawMessage, at time.Time, locked, replace bool) *coreRun {
	var env coreEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return nil
	}
	if env.Reader == "" {
		env.Reader = rid
	}
	r := &coreRun{State: "done", TookMs: env.TookMs, Raw: raw, env: &env}
	if !at.IsZero() {
		t := at
		r.At = &t
	}
	if !env.OK {
		r.State = "failed"
		r.Error = strings.Join(env.Errors, "; ")
		if r.Error == "" {
			r.Error = "the reader could read nothing from this core"
		}
		// A reader that needs types this build's symbols lack is off, not failed (it says what
		// would turn it on: the type donor, the debug package, MongoDB's reduced debug file).
		var needs string
		if json.Unmarshal(env.Facts["needs"], &needs) == nil && needs != "" {
			r.State = "off"
		}
	}
	if !locked {
		cs.mu.Lock()
		defer cs.mu.Unlock()
	}
	if cur := cs.runs[rid]; !replace && cur != nil && (cur.State == "queued" || cur.State == "running") {
		return cur
	}
	cs.runs[rid] = r
	return r
}

func (cs *coreRunState) writeCache(rid string, r *coreRun) {
	if r.Raw == nil {
		return
	}
	rec := coreCacheRecord{Reader: rid, State: r.State, Error: r.Error, TookMs: r.TookMs, Core: cs.id.String(), BuildID: cs.buildID, Envelope: r.Raw}
	if r.At != nil {
		rec.At = *r.At
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	dir := cs.cacheDir()
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	tmp := filepath.Join(dir, "."+rid+".tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(dir, rid+".json"))
	}
}

// enqueue puts readers on the queue (skipping those already queued or running) and starts the
// worker. Returns the ids actually queued.
func (cs *coreRunState) enqueue(rids []string, vars map[string]string) []string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var q []string
	for _, rid := range rids {
		if cur := cs.runs[rid]; cur != nil && (cur.State == "queued" || cur.State == "running") {
			continue
		}
		cs.runs[rid] = cs.keepResult(&coreRun{State: "queued"}, rid)
		cs.queue = append(cs.queue, rid)
		cs.vars[rid] = vars
		q = append(q, rid)
	}
	if !cs.working && len(cs.queue) > 0 {
		cs.working = true
		go cs.work()
	}
	return q
}

// keepResult carries the last stored envelope into a new state, so re-running a reader (or a
// re-run failing) does not take its earlier answer off the page. Caller holds cs.mu.
func (cs *coreRunState) keepResult(n *coreRun, rid string) *coreRun {
	if prev := cs.runs[rid]; prev != nil && prev.env != nil {
		n.Raw, n.env = prev.Raw, prev.env
		if n.At == nil {
			n.At = prev.At
		}
	}
	return n
}

// cancel stops a queued or running reader. A running one is interrupted in gdb.
func (cs *coreRunState) cancelRun(rid, why string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	r := cs.runs[rid]
	if r == nil {
		return false
	}
	switch r.State {
	case "queued":
		for i, q := range cs.queue {
			if q == rid {
				cs.queue = append(cs.queue[:i], cs.queue[i+1:]...)
				break
			}
		}
		delete(cs.vars, rid)
		cs.runs[rid] = cs.keepResult(&coreRun{State: "idle", Error: why}, rid)
		return true
	case "running":
		r.why = why
		if r.cancel != nil {
			r.cancel()
		}
		return true
	}
	return false
}

func (cs *coreRunState) work() {
	for {
		cs.mu.Lock()
		if len(cs.queue) == 0 {
			cs.working = false
			idle := cs.idle
			cs.mu.Unlock()
			if idle != nil {
				idle()
			}
			return
		}
		if many := cs.many; many != nil {
			reg, _ := coreReaders()
			rids, vars := cs.takeBatch(reg)
			cs.mu.Unlock()
			cs.runMany(rids, vars, many)
			continue
		}
		rid := cs.queue[0]
		cs.queue = cs.queue[1:]
		vars := cs.vars[rid]
		delete(cs.vars, rid)
		run := cs.run
		cs.mu.Unlock()
		cs.runOne(rid, vars, run)
	}
}

func (cs *coreRunState) runOne(rid string, vars map[string]string, run coreRunner) {
	reg, _ := coreReaders()
	var rd *coreReader
	if reg != nil {
		rd = reg.get(rid)
	}
	cs.mu.Lock()
	if rd == nil || run == nil {
		msg := "no such reader"
		if run == nil {
			msg = "no gdb session to run it in"
		}
		cs.runs[rid] = &coreRun{State: "failed", Error: msg}
		cs.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), coreReaderTimeout(rd.Cost))
	r := cs.keepResult(&coreRun{State: "running", cancel: cancel}, rid)
	cs.runs[rid] = r
	cs.mu.Unlock()
	defer cancel()

	start := time.Now()
	var (
		out   string
		err   error
		env   *coreEnvelope
		raw   json.RawMessage
		taken map[string]coreSecretIn
	)
	for attempt := 0; ; attempt++ {
		out, err = run(ctx, rd, vars)
		var secs map[string]map[string]coreSecretIn
		out, secs = coreTakeSecrets(out) // before anything reads or keeps the output (spec 12)
		taken = secs[rid]
		if err == nil {
			env, raw, err = parseCoreEnvelope(out, rid)
		}
		// gdb whose Python did not start (a restart of DBCanvas or the client cut a batch while
		// gdb was loading it) is tried once more before the reader is called failed.
		if err == nil || attempt > 0 || ctx.Err() != nil || !coreGDBPythonFailed(out+"\n"+err.Error()) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(coreGDBPythonRetryWait):
		}
	}
	took := time.Since(start).Milliseconds()
	now := time.Now()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if err != nil {
		msg := err.Error()
		switch {
		case r.why != "":
			msg = r.why
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			msg = fmt.Sprintf("stopped after %s, the budget for a reader of cost %q", coreReaderTimeout(rd.Cost), rd.Cost)
		}
		state := "failed"
		if r.why != "" {
			state = "idle"
		}
		cs.runs[rid] = cs.keepResult(&coreRun{State: state, Error: msg, TookMs: took, At: &now}, rid)
		return
	}
	done := cs.adopt(rid, raw, now, true, true)
	if done == nil {
		cs.runs[rid] = &coreRun{State: "failed", Error: "unreadable envelope", TookMs: took, At: &now}
		return
	}
	if env.TookMs == 0 {
		done.TookMs = took
	}
	cs.writeCache(rid, done)
	if cs.secrets != nil {
		cs.secrets(rid, taken)
	}
	if cs.store != nil {
		go cs.store(rid, raw)
	}
}

// coreGDBPythonFailed: gdb started without its Python (the reader could not run at all), which a
// second gdb normally does not repeat (PXC re-test 4: "Could not load the Python gdb module from
// /usr/share/gdb/python" once, after a service restart cut a batch).
func coreGDBPythonFailed(s string) bool {
	for _, k := range []string{"Could not load the Python gdb module", "Python scripting is not supported in this copy of GDB", "Python not initialized"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// coreGDBPythonRetryWait is the pause before trying a reader again after gdb's Python failed.
var coreGDBPythonRetryWait = 2 * time.Second

// envelopes is every stored envelope, sorted by reader id.
func (cs *coreRunState) envelopes() []*coreEnvelope {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	ids := make([]string, 0, len(cs.runs))
	for id, r := range cs.runs {
		if r.env != nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]*coreEnvelope, 0, len(ids))
	for _, id := range ids {
		out = append(out, cs.runs[id].env)
	}
	return out
}

// ---------------------------------------------------------------- the node side

// coreNodeDirs are where a core's results live on the analysis node, first choice first.
func coreNodeDirs(core string) []string {
	return []string{gdbCoreMount + "/" + core + ".readers", "/var/tmp/dbcanvas-core-readers/" + core + ".readers"}
}

const coreReaderStage = "/var/tmp"

func coreStagedName(rid string) string { return ".dbc-reader-" + rid + ".py" }

var coreVarName = regexp.MustCompile(`^DBC_[A-Z0-9_]{1,40}$`)

// pyAssignments renders the reader variables as one `python` line. JSON string literals are valid
// Python string literals, so nothing in a value can break out of the assignment.
func pyAssignments(vars map[string]string) string {
	// Always assigned (None when not given), so nothing is left over from an earlier reader or core.
	names := []string{"DBC_TEXT", "DBC_BESIDE", "DBC_TYPE_DONOR", "DBC_CORE_FACTS", "DBC_SYMBOLS_ONLY"}
	fixed := len(names)
	vals := map[string]string{}
	for k, v := range vars {
		if coreVarName.MatchString(k) {
			vals[k] = v
			if !containsStr(names, k) {
				names = append(names, k)
			}
		}
	}
	sort.Strings(names[fixed:])
	var parts []string
	for _, n := range names {
		v, ok := vals[n]
		switch {
		case n == "DBC_TEXT":
			parts = append(parts, "DBC_TEXT = 0") // machine mode, whatever a person set before
		case !ok:
			parts = append(parts, n+" = None") // nothing left over from an earlier reader
		default:
			b, _ := json.Marshal(v)
			parts = append(parts, n+" = "+string(b))
		}
	}
	// Readers that read the donor from the environment (the Valkey ones) see it there too.
	if v, ok := vals["DBC_TYPE_DONOR"]; ok && v != "" {
		b, _ := json.Marshal(v)
		parts = append(parts, `import os as _dbc_os; _dbc_os.environ["DBC_TYPE_DONOR"] = _dbc_os.environ["VALKEY_TYPES"] = `+string(b))
	}
	return "python " + strings.Join(parts, "; ")
}

// coreStoreOnNode writes an envelope beside the core (or in /var/tmp when that is read-only).
func (a *App) coreStoreOnNode(tgt gdbTarget, core string) func(rid string, raw json.RawMessage) {
	return func(rid string, raw json.RawMessage) {
		ctx, cancel := context.WithTimeout(withEngine(context.Background(), a.depEngine(Stack{ID: tgt.StackID}, tgt.NodeID)), 30*time.Second)
		defer cancel()
		dirs := coreNodeDirs(core)
		res, err := a.engCtx(ctx).Exec(ctx, tgt.ContainerID, []string{"sh", "-c",
			`for d in "$1" "$2"; do mkdir -p "$d" 2>/dev/null && [ -w "$d" ] && { echo "$d"; exit 0; }; done; exit 1`,
			"sh", dirs[0], dirs[1]}, nil)
		if err != nil || res.Code != 0 {
			return
		}
		dir := strings.TrimSpace(res.Stdout)
		_ = a.engCtx(ctx).CopyFile(ctx, tgt.ContainerID, dir, rid+".json", 0o644, raw)
	}
}

// coreLoadFromNode reads results stored on the node, for a core whose host cache is empty (opened
// from another DBCanvas, or the cache was cleared).
func (a *App) coreLoadFromNode(ctx context.Context, tgt gdbTarget, cs *coreRunState) {
	cs.mu.Lock()
	if cs.loaded {
		cs.mu.Unlock()
		return
	}
	cs.loaded = true
	cs.mu.Unlock()
	dirs := coreNodeDirs(cs.id.Core)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := a.engCtx(ctx).Exec(ctx, tgt.ContainerID, []string{"sh", "-c",
		`for d in "$1" "$2"; do [ -d "$d" ] || continue; for f in "$d"/*.json; do [ -f "$f" ] || continue; printf '@@FILE %s\n' "$(basename "$f" .json)"; tr -d '\n' < "$f"; echo; done; done; exit 0`,
		"sh", dirs[0], dirs[1]}, nil)
	if err != nil {
		return
	}
	for _, rec := range parseNodeStore(res.Stdout) {
		cs.mu.Lock()
		have := cs.runs[rec.rid] != nil && cs.runs[rec.rid].env != nil
		cs.mu.Unlock()
		if have {
			continue
		}
		if r := cs.adopt(rec.rid, rec.raw, time.Time{}, false, false); r != nil {
			cs.mu.Lock()
			cs.writeCache(rec.rid, r)
			cs.mu.Unlock()
		}
	}
}

type nodeStoreRec struct {
	rid string
	raw json.RawMessage
}

func parseNodeStore(out string) []nodeStoreRec {
	var recs []nodeStoreRec
	lines := strings.Split(out, "\n")
	for i := 0; i+1 < len(lines); i++ {
		rid, ok := strings.CutPrefix(lines[i], "@@FILE ")
		if !ok {
			continue
		}
		body := strings.TrimSpace(lines[i+1])
		if json.Valid([]byte(body)) {
			recs = append(recs, nodeStoreRec{rid: strings.TrimSpace(rid), raw: json.RawMessage(body)})
		}
		i++
	}
	return recs
}

// ---------------------------------------------------------------- HTTP

// coreContext resolves {core} to its analysis target and state, writing the error itself.
func (a *App) coreContext(w http.ResponseWriter, r *http.Request) (gdbTarget, *coreRunState, bool) {
	id, err := parseCoreID(r.PathValue("core"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return gdbTarget{}, nil, false
	}
	// The same gate as the gdb session: the caller owns the stack and the node is running.
	r.SetPathValue("id", strconv.FormatInt(id.StackID, 10))
	r.SetPathValue("nid", id.NodeID)
	tgt, ok := a.gdbContext(w, r)
	if !ok {
		return gdbTarget{}, nil, false
	}
	cs := a.coreWire(tgt, id)
	a.coreLoadFromNode(r.Context(), tgt, cs)
	return tgt, cs, true
}

// coreOnClient answers 404 for a core that is not on the analysis client (not collected yet, or
// deleted), instead of queueing readers that can only fail.
func (a *App) coreOnClient(w http.ResponseWriter, r *http.Request, tgt gdbTarget, core string) bool {
	if gdbSafeCoreName(core) != nil {
		writeErr(w, http.StatusBadRequest, "bad core name")
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := a.engCtx(withEngine(ctx, a.depEngine(Stack{ID: tgt.StackID}, tgt.NodeID))).Exec(ctx, tgt.ContainerID,
		[]string{"sh", "-c", `[ -r "$1" ]`, "sh", coreClientPath(core)}, nil)
	if err == nil && res.Code != 0 {
		writeErr(w, http.StatusNotFound, "the core "+core+" is not on the analysis client (not collected yet, or deleted)")
		return false
	}
	return true
}

// coreWire returns a core's state with the runner, the node store and the idle hook set.
func (a *App) coreWire(tgt gdbTarget, id coreID) *coreRunState {
	cs := coreStateFor(id, tgt.BuildID)
	cs.mu.Lock()
	cs.many = a.coreRunBatch(tgt, id.Core)
	cs.store = a.coreStoreOnNode(tgt, id.Core)
	cs.secrets = a.coreKeepSecrets(id)
	cs.mu.Unlock()
	return cs
}

// coreReaderInfo is one registry entry in the API.
type coreReaderInfo struct {
	*coreReader
	Applies   bool   `json:"applies"`
	TimeoutS  int    `json:"timeout_s"`
	ScriptURL string `json:"scriptUrl"`
	Command   string `json:"command"` // the by-hand command line
	// For one core (?core=): what the app gives this reader on that core's analysis client, so
	// the by-hand command names the real paths: Valkey's type donor, MongoDB's reduced debug
	// directory.
	TypeDonor string `json:"typeDonor,omitempty"`
	DebugDir  string `json:"debugDir,omitempty"`
}

// coreReaderInfoFor is a reader as GET /api/gdb/readers lists it; o is the core's gdb options
// (its preparation) when the list is for one core, else empty.
func coreReaderInfoFor(rd *coreReader, product string, o coreGDBOpts) coreReaderInfo {
	in := coreReaderInfo{coreReader: rd, Applies: rd.applies(product), TimeoutS: int(coreReaderTimeout(rd.Cost).Seconds()),
		ScriptURL: "/api/gdb/readers/" + rd.ID + "/script"}
	if rd.Engine == "valkey" {
		in.TypeDonor = o.TypeDonor
	}
	if rd.Engine == "mongodb" && rd.Needs == "debuginfo" && strings.Contains(o.DebugDir, "/mongodb-thin/") {
		in.DebugDir = o.DebugDir
	}
	in.Command = coreByHandCommandWith(rd, in.TypeDonor, in.DebugDir)
	return in
}

// coreByHandDonor is where the preparation builds Valkey's type donor on an analysis client
// (coreprep_install.go), with the version and arch left to fill in when no core names them.
const coreByHandDonor = corePrepCacheDir + "/valkey-donor/VERSION-ARCH/valkey-server"

// coreByHandCommand is the command line a person runs: with Valkey's type donor in the
// environment (V-9: without it every valkey.* reader says "no types"), and a MongoDB type reader
// pointed at the reduced debug file's directory.
func coreByHandCommand(rd *coreReader) string { return coreByHandCommandWith(rd, "", "") }

// coreByHandCommandWith names the core's real donor and debug directory when they are known.
func coreByHandCommandWith(rd *coreReader, donor, debugDir string) string {
	cmd := "gdb -q -batch -nx "
	switch {
	case rd.Engine == "valkey":
		if donor == "" {
			donor = coreByHandDonor
		}
		cmd = "DBC_TYPE_DONOR=" + donor + " " + cmd
	case rd.Engine == "mongodb" && rd.Needs == "debuginfo":
		if debugDir == "" {
			debugDir = corePrepCacheDir + "/mongodb-thin/BUILD_ID"
		}
		cmd += "-iex 'set debug-file-directory " + debugDir + "' "
	}
	return cmd + "-ex 'set pagination off' -x " + rd.ID + ".py BINARY CORE"
}

// GET /api/gdb/readers[?product=|?engine=|?core=]
func (a *App) handleCoreReaderList(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	reg, regErr := coreReaders()
	product := r.URL.Query().Get("product")
	engine := r.URL.Query().Get("engine")
	var opts coreGDBOpts
	if c := r.URL.Query().Get("core"); c != "" {
		r.SetPathValue("core", c)
		tgt, _, ok := a.coreContext(w, r)
		if !ok {
			return
		}
		product = tgt.Product
		if id, err := parseCoreID(c); err == nil {
			opts = coreGDBOptsFor(tgt, id.Core)
		}
	}
	out := []coreReaderInfo{}
	for _, rd := range reg.Readers {
		if rd.Hidden {
			continue
		}
		if engine != "" && !containsStr(kitEngines(engine), rd.Engine) {
			continue
		}
		out = append(out, coreReaderInfoFor(rd, product, opts))
	}
	resp := map[string]any{"readers": out, "engines": []string{"any", "mysql", "galera", "postgres", "mongodb", "valkey"}}
	if product != "" {
		resp["product"], resp["engine"] = product, coreEngineOf(product)
	}
	if regErr != nil {
		resp["errors"] = []string{regErr.Error()}
	}
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/gdb/readers/{rid}/script
func (a *App) handleCoreReaderScript(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	reg, _ := coreReaders()
	rd := reg.get(r.PathValue("rid"))
	if rd == nil {
		writeErr(w, http.StatusNotFound, "no such reader")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if r.URL.Query().Get("download") != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+rd.ID+`.py"`)
	}
	_, _ = w.Write([]byte(rd.body))
}

// GET /api/gdb/kit?engine=
func (a *App) handleCoreKit(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	reg, _ := coreReaders()
	engine := r.URL.Query().Get("engine")
	b, err := reg.buildCoreKit(engine)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := "dbcanvas-core-kit-" + engine
	if engine == "" {
		name = "dbcanvas-core-kit-all"
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.tar.gz"`)
	_, _ = w.Write(b)
}

type coreReaderStateOut struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Engine   string     `json:"engine"`
	State    string     `json:"state"`
	Cost     string     `json:"cost"`
	Needs    string     `json:"needs"`
	View     string     `json:"view,omitempty"`
	After    []string   `json:"after,omitempty"`
	TimeoutS int        `json:"timeout_s"`
	TookMs   int64      `json:"took_ms,omitempty"`
	At       *time.Time `json:"at,omitempty"`
	Error    string     `json:"error,omitempty"`
	Applies  bool       `json:"applies"`
	Why      string     `json:"why,omitempty"`     // why it failed or is idle again
	Summary  string     `json:"summary,omitempty"` // one line: "read in 2.1 s · 2 notes"
	Partial  bool       `json:"partial,omitempty"` // read, but some fields or parts failed
	OK       *bool      `json:"ok,omitempty"`
	Notes    int        `json:"notes,omitempty"`
	Errors   int        `json:"errors,omitempty"`
	Versions any        `json:"versions,omitempty"`
	// By hand on this core: the client's real type donor / reduced debug directory.
	TypeDonor string `json:"typeDonor,omitempty"`
	DebugDir  string `json:"debugDir,omitempty"`
	Command   string `json:"command,omitempty"`
}

// GET /api/gdb/cores/{core}/readers
func (a *App) handleCoreReaderStates(w http.ResponseWriter, r *http.Request) {
	tgt, cs, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	reg, _ := coreReaders()
	out := []coreReaderStateOut{}
	gopts := coreGDBOptsFor(tgt, cs.id.Core)
	cs.mu.Lock()
	running := ""
	queued := []string{}
	for _, rd := range reg.Readers {
		run := cs.runs[rd.ID]
		if rd.Hidden && run == nil {
			continue
		}
		if !rd.applies(tgt.Product) && run == nil {
			continue
		}
		o := coreReaderStateOut{ID: rd.ID, Title: rd.Title, Engine: rd.Engine, State: "idle", Cost: rd.Cost, Needs: rd.Needs,
			View: rd.View, After: rd.After, TimeoutS: int(coreReaderTimeout(rd.Cost).Seconds()), Versions: rd.Versions,
			Applies: rd.applies(tgt.Product)}
		hand := coreReaderInfoFor(rd, tgt.Product, gopts)
		o.TypeDonor, o.DebugDir, o.Command = hand.TypeDonor, hand.DebugDir, hand.Command
		if run != nil {
			o.State, o.TookMs, o.At, o.Error, o.Why = run.State, run.TookMs, run.At, run.Error, run.Error
			if run.env != nil {
				okv := run.env.OK
				o.OK, o.Notes, o.Errors = &okv, len(run.env.Notes), len(run.env.Errors)
				o.Partial = okv && len(run.env.Errors) > 0
				o.Summary = coreRunSummary(run)
			}
			if run.State == "running" {
				running = rd.ID
			}
		}
		out = append(out, o)
	}
	queued = append(queued, cs.queue...)
	cs.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"core": cs.id.String(), "engine": coreEngineOf(tgt.Product), "product": tgt.Product, "buildId": tgt.BuildID,
		"readers": out, "running": running, "queue": queued,
	})
}

func coreRunSummary(r *coreRun) string {
	t := fmt.Sprintf("read in %.1f s", float64(r.TookMs)/1000)
	if r.env != nil {
		if !r.env.OK {
			t = "nothing read"
		} else if len(r.env.Errors) > 0 {
			t += " · partial"
		}
		if n := len(r.env.Notes); n > 0 {
			t += fmt.Sprintf(" · %d note(s)", n)
		}
	}
	return t
}

type coreRunBody struct {
	Vars map[string]string `json:"vars"`
}

func readCoreRunBody(r *http.Request) map[string]string {
	var b coreRunBody
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10)).Decode(&b)
	}
	out := map[string]string{}
	for k, v := range b.Vars {
		if coreVarName.MatchString(k) && k != "DBC_TEXT" {
			out[k] = v
		}
	}
	return out
}

// POST /api/gdb/cores/{core}/readers/{rid}
func (a *App) handleCoreReaderRun(w http.ResponseWriter, r *http.Request) {
	tgt, cs, ok := a.coreContext(w, r)
	if !ok || !a.coreOnClient(w, r, tgt, cs.id.Core) {
		return
	}
	reg, _ := coreReaders()
	rid := r.PathValue("rid")
	if reg.get(rid) == nil {
		writeErr(w, http.StatusNotFound, "no such reader")
		return
	}
	q := cs.enqueue([]string{rid}, readCoreRunBody(r))
	writeJSON(w, http.StatusAccepted, map[string]any{"core": cs.id.String(), "queued": coreNonNil(q)})
}

// POST /api/gdb/cores/{core}/readers?set=cheap|all
func (a *App) handleCoreReaderRunSet(w http.ResponseWriter, r *http.Request) {
	tgt, cs, ok := a.coreContext(w, r)
	if !ok || !a.coreOnClient(w, r, tgt, cs.id.Core) {
		return
	}
	set := r.URL.Query().Get("set")
	if set == "" {
		set = "cheap"
	}
	if set != "cheap" && set != "all" {
		writeErr(w, http.StatusBadRequest, "set is cheap or all")
		return
	}
	reg, _ := coreReaders()
	rids := coreSetFor(reg, tgt.Product, set)
	if r.URL.Query().Get("rerun") == "" {
		// Already read: not again, unless asked. One that was off (it needed types the core
		// had not got then), failed, or was read without types the core has now is run.
		typesNow := !coreGDBOptsFor(tgt, cs.id.Core).SymbolsOnly
		cs.mu.Lock()
		var keep []string
		for _, id := range rids {
			if run := cs.runs[id]; run == nil || run.env == nil || run.State == "off" || run.State == "failed" || coreReadWithoutTypes(run, typesNow) {
				keep = append(keep, id)
			}
		}
		cs.mu.Unlock()
		rids = keep
	}
	q := cs.enqueue(rids, readCoreRunBody(r))
	writeJSON(w, http.StatusAccepted, map[string]any{"core": cs.id.String(), "set": set, "queued": coreNonNil(q)})
}

// coreSetFor: "cheap" is every applicable cost=seconds reader, "all" every applicable reader
// (cheapest first); each in `after` order.
func coreSetFor(reg *coreRegistry, product, set string) []string {
	var pick []*coreReader
	for _, rd := range reg.Readers {
		if rd.Hidden || !rd.applies(product) {
			continue
		}
		if set == "cheap" && rd.Cost != "seconds" {
			continue
		}
		pick = append(pick, rd)
	}
	rank := map[string]int{"seconds": 0, "tens": 1, "minutes": 2}
	ordered := orderByAfter(pick)
	if set == "all" {
		// cheapest first, but never before something it reads after
		sort.SliceStable(ordered, func(i, j int) bool { return rank[ordered[i].Cost] < rank[ordered[j].Cost] })
		ordered = orderByAfterStable(ordered)
	}
	out := make([]string, 0, len(ordered))
	for _, rd := range ordered {
		out = append(out, rd.ID)
	}
	return out
}

// orderByAfterStable keeps the given order except where a reader would run before one it names in
// `after`: then the named one is pulled ahead of it.
func orderByAfterStable(rs []*coreReader) []*coreReader {
	in := map[string]*coreReader{}
	for _, r := range rs {
		in[r.ID] = r
	}
	done, visiting := map[string]bool{}, map[string]bool{}
	var out []*coreReader
	var visit func(r *coreReader)
	visit = func(r *coreReader) {
		if done[r.ID] || visiting[r.ID] {
			return
		}
		visiting[r.ID] = true
		for _, d := range r.After {
			if in[d] != nil {
				visit(in[d])
			}
		}
		visiting[r.ID] = false
		done[r.ID] = true
		out = append(out, r)
	}
	for _, r := range rs {
		visit(r)
	}
	return out
}

// DELETE /api/gdb/cores/{core}/readers/{rid} — cancel a queued or running reader.
func (a *App) handleCoreReaderCancel(w http.ResponseWriter, r *http.Request) {
	_, cs, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	if !cs.cancelRun(r.PathValue("rid"), "cancelled") {
		writeErr(w, http.StatusConflict, "that reader is not queued or running")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": r.PathValue("rid")})
}

// GET /api/gdb/cores/{core}/readers/{rid}
func (a *App) handleCoreReaderResult(w http.ResponseWriter, r *http.Request) {
	_, cs, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	rid := r.PathValue("rid")
	cs.mu.Lock()
	run := cs.runs[rid]
	var resp map[string]any
	if run != nil && run.Raw != nil {
		_ = json.Unmarshal(run.Raw, &resp)
	}
	state, errText := "idle", ""
	var at *time.Time
	if run != nil {
		state, errText, at = run.State, run.Error, run.At
	}
	cs.mu.Unlock()
	if resp == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"reader": rid, "state": state, "error": errText})
		return
	}
	resp["state"] = state
	if at != nil {
		resp["at"] = at
	}
	if errText != "" {
		resp["error"] = errText
	}
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/gdb/cores/{core}/waits
func (a *App) handleCoreWaits(w http.ResponseWriter, r *http.Request) {
	_, cs, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, mergeCoreWaits(cs.envelopes()))
}

// GET /api/gdb/cores/{core}/verdict
func (a *App) handleCoreVerdict(w http.ResponseWriter, r *http.Request) {
	tgt, cs, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	envs := cs.envelopes()
	in := coreVerdictInput{Envs: envs, Waits: mergeCoreWaits(envs), Engine: coreEngineOf(tgt.Product),
		Take: readCoreTakeRecord(coreDirOf(tgt, cs.id.Core), cs.id.Core)}
	if v, ok := a.gdbSessions.Load(tgt.key()); ok {
		sess := v.(*gdbSession)
		sess.mu.Lock()
		if sess.cli != nil && sess.core == cs.id.Core && sess.status == "ready" {
			in.SessionOpen, in.SessionSignal, in.Diagnosis = true, sess.signal, sess.verdict
		}
		sess.mu.Unlock()
	}
	v := buildCoreVerdict(in)
	v.Beside = a.coreBesideCached(r.Context(), tgt, cs.id.Core)
	v.TakenBy = coreQRAnnotate(coreQRLinkFor(coreDirOf(tgt, cs.id.Core), cs.id.Core), in.Waits)
	writeJSON(w, http.StatusOK, v)
}

func coreNonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
