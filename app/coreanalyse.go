package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// coreanalyse.go — what joins the four parts of the Core dump page together:
//
//   - POST /api/gdb/cores/{core}/analyse runs the analysis-client preparation (coreprep.go) for
//     one core, then queues the cheap readers (corereaders_run.go);
//   - the cores list (corereaders_list.go) shows each core's preparation as state, steps and
//     progress, and the nodes a core can be taken of (coretake.go) with what is offered there;
//   - the readers' runner and the interactive session start gdb with the preparation's rules
//     (symbols only, debug directory, type donor, core facts) and the beside directory.
//
// The beside directory. Where DBCanvas takes a core, the collector writes what the core cannot
// hold into `<core>.beside/` next to it (/var/crash on the node); collecting a core to an analysis
// client carries that directory with it, so on the client it is `/coredumps/<core>.beside`, the
// same name. A core brought by hand may have one there too.

const corePrepTimeout = 90 * time.Minute

// coreBesideDir is the beside directory of a core on the analysis client.
func coreBesideDir(core string) string { return gdbCoreMount + "/" + core + ".beside" }

// coreClientPath is a core's path on the analysis client.
func coreClientPath(core string) string { return gdbCoreMount + "/" + core }

// coreGDBOptsFor is how a gdb on this core starts: the preparation's rules when it ran, else the
// engine's default (MongoDB is symbols-only: its debug file is never handed to gdb whole).
func coreGDBOptsFor(tgt gdbTarget, core string) coreGDBOpts {
	if st := corePrepSnapshot(tgt.ContainerID, coreClientPath(core)); st != nil && st.Status != "running" {
		return st.gdbOpts()
	}
	o := coreGDBOpts{}
	if coreEngineOf(tgt.Product) == "mongodb" {
		o.SymbolsOnly = true
	}
	if p, ok := coreFactsSeen.Load(tgt.ContainerID + "\x00" + coreClientPath(core)); ok {
		o.FactsPath = p.(string)
	}
	return o
}

// coreFactsSeen remembers where the core check wrote core-facts.json for a core the readers ran
// on without a preparation: container + "\x00" + core path → path on the client.
var coreFactsSeen sync.Map

// coreEnsureFacts runs the preparation's core check once for a core that was not prepared, so the
// readers have DBC_CORE_FACTS. It returns the facts file's path, or "".
func (a *App) coreEnsureFacts(ctx context.Context, tgt gdbTarget, core string) string {
	cp := coreClientPath(core)
	if st := corePrepSnapshot(tgt.ContainerID, cp); st != nil && st.FactsPath != "" {
		return st.FactsPath
	}
	key := tgt.ContainerID + "\x00" + cp
	if p, ok := coreFactsSeen.Load(key); ok {
		return p.(string)
	}
	fctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	f, err := a.coreFactsRemote(fctx, tgt.ContainerID, cp, coreBesideDir(core))
	if err != nil {
		coreFactsSeen.Store(key, "") // not again for this core: the readers say what they lack
		return ""
	}
	p, err := a.coreFactsStore(fctx, tgt.ContainerID, cp, f)
	if err != nil {
		p = ""
	}
	coreFactsSeen.Store(key, p)
	return p
}

// coreReaderVars are the variables every reader on this core gets, unless the request set them.
func (a *App) coreReaderVars(ctx context.Context, tgt gdbTarget, core string, vars map[string]string) map[string]string {
	if vars == nil {
		vars = map[string]string{}
	}
	if _, ok := vars["DBC_BESIDE"]; !ok {
		vars["DBC_BESIDE"] = coreBesideDir(core)
	}
	o := coreGDBOptsFor(tgt, core)
	if _, ok := vars["DBC_TYPE_DONOR"]; !ok && o.TypeDonor != "" {
		vars["DBC_TYPE_DONOR"] = o.TypeDonor
	}
	if _, ok := vars["DBC_CORE_FACTS"]; !ok {
		if p := a.coreEnsureFacts(ctx, tgt, core); p != "" {
			vars["DBC_CORE_FACTS"] = p
		}
	}
	if o.SymbolsOnly {
		vars["DBC_SYMBOLS_ONLY"] = "1"
	}
	// masked values carry a Reveal ref and the reader prints their values on a line of their own,
	// which the runner takes out before anything keeps the output (corereaders_secrets.go)
	vars["DBC_SECRETS"] = "1"
	return vars
}

// ---------------------------------------------------------------- analyse

var corePrepStart sync.Mutex

// POST /api/gdb/cores/{core}/analyse → 202. Prepares the analysis client for the core (the right
// build's debug packages, the types, the core check), then queues the cheap readers. The cores
// list shows the steps while it runs.
func (a *App) handleCoreAnalyse(w http.ResponseWriter, r *http.Request) {
	if a.coreUploadAnalyse(w, r) { // an uploaded core (coreupload.go)
		return
	}
	id, err := parseCoreID(r.PathValue("core"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	r.SetPathValue("id", strconv.FormatInt(id.StackID, 10))
	r.SetPathValue("nid", id.NodeID)
	if coreIsHelperNode(id.NodeID) {
		// A core with no analysis client yet: the stack's hidden one is built for it (corehelper.go).
		a.coreHelperAnalyse(w, r, id)
		return
	}
	tgt, ok := a.gdbContext(w, r)
	if !ok {
		return
	}
	// {"withTypes": true}: build MongoDB's reduced debug file (a 3 GB download) so the readers
	// that need types run. An empty body is the default (symbols only for MongoDB).
	var body struct {
		WithTypes bool `json:"withTypes"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	}
	cp := coreClientPath(id.Core)
	corePrepStart.Lock()
	if st := corePrepSnapshot(tgt.ContainerID, cp); st != nil && st.Status == "running" {
		corePrepStart.Unlock()
		writeJSON(w, http.StatusAccepted, map[string]any{"core": id.String(), "state": "preparing", "already": true})
		return
	}
	// Shown as "preparing" from now, not from the preparation's first step.
	corePrepMu.Lock()
	corePrepStates.Store(tgt.ContainerID+"\x00"+cp, newCorePrepState(cp))
	corePrepMu.Unlock()
	corePrepStart.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(withEngine(context.Background(), a.depEngine(Stack{ID: tgt.StackID}, tgt.NodeID)), corePrepTimeout)
		defer cancel()
		st := a.corePrepare(ctx, tgt.ContainerID, corePrepInput{Core: cp, Product: tgt.Product, Major: tgt.Major,
			Version: tgt.Version, OS: tgt.OS, Beside: coreBesideDir(id.Core), WithTypes: body.WithTypes,
			Proxy: a.linuxClientProxy(tgt.StackID, tgt.NodeID)}, nil)
		a.coreAfterPrepare(tgt, id, st)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"core": id.String(), "state": "preparing"})
}

// coreAfterPrepare closes a session opened before the preparation and queues the readers Analyse
// runs: the cheap ones, and any that failed or read without the types this build now has.
func (a *App) coreAfterPrepare(tgt gdbTarget, id coreID, st *corePrepState) {
	if st == nil || (st.Status != "ready" && st.Status != "limited") {
		return
	}
	// A session already open on this core was started without the preparation's rules: it
	// is reopened by the readers (or the page) when nobody is using it.
	if v, ok := a.gdbSessions.Load(tgt.key()); ok {
		sess := v.(*gdbSession)
		sess.mu.Lock()
		stale := sess.cli != nil && sess.core == id.Core
		sess.mu.Unlock()
		sess.submu.Lock()
		watched := len(sess.subs) > 0
		sess.submu.Unlock()
		if stale && !watched {
			sess.teardown("the analysis client was prepared for this core: it opens again with the debug packages")
		}
	}
	cs := a.coreWire(tgt, id)
	reg, _ := coreReaders()
	if reg == nil {
		return
	}
	var todo []string
	cs.mu.Lock()
	cheap := map[string]bool{}
	for _, rid := range coreSetFor(reg, tgt.Product, "cheap") {
		cheap[rid] = true
	}
	typesNow := !coreGDBOptsFor(tgt, id.Core).SymbolsOnly
	for _, rid := range coreSetFor(reg, tgt.Product, "all") {
		if coreAnalyseRerun(cs.runs[rid], cheap[rid]) || coreReadWithoutTypes(cs.runs[rid], typesNow) {
			todo = append(todo, rid)
		}
	}
	cs.mu.Unlock()
	cs.enqueue(todo, nil)
}

// ---------------------------------------------------------------- the cores list's view of it

// coreStepOut is one line of the page's "Preparing" card.
type coreStepOut struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
	State string `json:"state"` // done | running | todo | failed | warn
}

// corePrepView is a core's state in the list: new (never prepared), preparing, ready, limited
// (readable, without some of what the build needs) or failed, with the steps and progress.
func corePrepView(tgt gdbTarget, core string, readersDone int) (state string, steps []coreStepOut, progress *int, why string, warnings []string) {
	st := corePrepSnapshot(tgt.ContainerID, coreClientPath(core))
	if st == nil {
		if readersDone > 0 {
			return "ready", nil, nil, "", nil
		}
		return "new", nil, nil, "", nil
	}
	finished := 0.0
	for _, s := range st.Steps {
		o := coreStepOut{ID: s.ID, Title: s.Title, Text: s.Detail}
		switch s.State {
		case "pending":
			o.State = "todo"
		case "running":
			o.State = "running"
			if s.M > 0 {
				finished += float64(s.N) / float64(s.M)
				if o.Text == "" {
					o.Text = fmt.Sprintf("%d of %d", s.N, s.M)
				}
			}
		case "skipped":
			o.State = "done"
			if o.Text == "" {
				o.Text = "not needed for this core"
			}
			finished++
		case "warn":
			o.State = "warn"
			finished++
		case "failed":
			o.State = "failed"
			finished++
			if why == "" {
				why = s.Title + ": " + s.Detail
			}
		default:
			o.State = "done"
			finished++
		}
		steps = append(steps, o)
	}
	switch st.Status {
	case "running":
		state = "preparing"
		if n := len(st.Steps); n > 0 {
			p := int(finished * 100 / float64(n))
			progress = &p
		}
	case "ready", "limited", "failed":
		state = st.Status
	default:
		state = "preparing"
	}
	if state == "limited" && st.SymbolsOnly && st.ThinDebug == "" {
		warnings = append(warnings, "symbols only: stacks by function name; readers that need types stay off")
	}
	warnings = append(warnings, st.Warnings...)
	return state, steps, progress, why, warnings
}

// ---------------------------------------------------------------- nodes a core can be taken of

type coreCan struct {
	OK  bool   `json:"ok"`
	Why string `json:"why,omitempty"`
}

type coreTakeNode struct {
	StackID   int64  `json:"stackId"`
	NodeID    string `json:"nodeId"`
	Label     string `json:"label"`
	StackName string `json:"stackName"`
	Engine    string `json:"engine"`
	NodeKind  string `json:"nodeKind"` // vm | container
	Cluster   string `json:"cluster,omitempty"`
	CanTake   struct {
		Live  coreCan `json:"live"`
		Abort coreCan `json:"abort"`
		Arm   coreCan `json:"arm"` // wait for the next crash (corearm.go)
	} `json:"can"`
	// Armed: the node waits for its next crash (corearm.go), with what arming changed.
	Armed *coreArm `json:"armed,omitempty"`
}

// coreNodeFactsSeen keeps what the last take's probe found on a node, so the list can say whether
// an abort is offered there without running anything: captureKey → coreNodeFactsAt.
var coreNodeFactsSeen sync.Map

type coreNodeFactsAt struct {
	f  coreNodeFacts
	at time.Time
}

// coreNodeFactsTTL is how long a probe's answer stands in for a new one in the list.
const coreNodeFactsTTL = 30 * time.Minute

// coreTakeNodes is every running node of a supported engine in the caller's stacks.
func (a *App) coreTakeNodes() []coreTakeNode {
	out := []coreTakeNode{}
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		frames := map[string]designFrame{}
		for _, f := range doc.Frames {
			frames[f.ID] = f
		}
		for _, n := range doc.Nodes {
			engine := coreTakeEngine(n.Type)
			if engine == "" {
				continue
			}
			dep, err := a.store.GetDeployment(st.ID, n.ID)
			if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
				continue
			}
			label := n.Label
			if label == "" {
				label = n.ID
			}
			tn := coreTakeNode{StackID: st.ID, NodeID: n.ID, Label: label, StackName: st.Name, Engine: engine, NodeKind: "container"}
			vm := isLimaID(dep.ContainerID)
			if vm {
				tn.NodeKind = "vm"
			}
			if f, ok := frames[n.FrameID]; ok && n.FrameID != "" {
				tn.Cluster = f.Label
				if tn.Cluster == "" {
					tn.Cluster = f.Type
				}
			}
			tn.CanTake.Live = coreCan{OK: true}
			tn.CanTake.Abort = coreAbortOffer(st.ID, n.ID, vm)
			tn.CanTake.Arm = coreArmOffer(vm)
			tn.Armed = coreArmView(st.ID, n.ID)
			out = append(out, tn)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StackName != out[j].StackName {
			return out[i].StackName < out[j].StackName
		}
		return out[i].Label < out[j].Label
	})
	return out
}

// coreAbortOffer is whether the list offers an abort on a node: from the last probe when there is
// a recent one (coreAbortEligible, the rule the take applies), else by the node's kind, saying the
// rest is checked when the core is taken.
func coreAbortOffer(stackID int64, nodeID string, vm bool) coreCan {
	if v, ok := coreNodeFactsSeen.Load(captureKey(stackID, nodeID, coreTakeKind)); ok {
		if fa := v.(coreNodeFactsAt); time.Since(fa.at) < coreNodeFactsTTL {
			ok, why := coreAbortEligible(fa.f)
			return coreCan{OK: ok, Why: why}
		}
	}
	if vm {
		return coreCan{OK: true, Why: "checked when you take: the core size limit, core_pattern and, for MySQL, core_file"}
	}
	return coreCan{OK: true, Why: "checked when you take: a container keeps a fatal core only where the Docker host's core_pattern is a plain file name"}
}

// coreRememberFacts records a probe's answer for the list.
func coreRememberFacts(stackID int64, nodeID string, f coreNodeFacts) {
	coreNodeFactsSeen.Store(captureKey(stackID, nodeID, coreTakeKind), coreNodeFactsAt{f: f, at: time.Now()})
}

// coreBesideListing is the beside directory's files on the analysis client, for the verdict.
func (a *App) coreBesideListing(ctx context.Context, tgt gdbTarget, core string) []coreBesideFile {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := a.engCtx(ctx).Exec(ctx, tgt.ContainerID, []string{"sh", "-c",
		`[ -d "$B" ] || exit 0; cd "$B" && find . -maxdepth 2 -type f -printf '%s\t%P\n' 2>/dev/null | sort -k2 | head -200`},
		[]string{"B=" + coreBesideDir(core)})
	if err != nil {
		return nil
	}
	return parseCoreBeside(res.Stdout)
}

// coreBesideCache keeps a core's beside listing for a few minutes: the verdict is polled.
var coreBesideCache sync.Map // container + "\x00" + core → coreBesideAt

type coreBesideAt struct {
	files []coreBesideFile
	at    time.Time
}

func (a *App) coreBesideCached(ctx context.Context, tgt gdbTarget, core string) []coreBesideFile {
	key := tgt.ContainerID + "\x00" + core
	if v, ok := coreBesideCache.Load(key); ok && time.Since(v.(coreBesideAt).at) < 5*time.Minute {
		return v.(coreBesideAt).files
	}
	files := a.coreBesideListing(ctx, tgt, core)
	coreBesideCache.Store(key, coreBesideAt{files: files, at: time.Now()})
	return files
}

// coreBesideFile is one file collected beside a core.
type coreBesideFile struct {
	Label string `json:"label"`
	Text  string `json:"text"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// coreBesideWhat names the files the collector writes.
var coreBesideWhat = map[string]string{
	"error.log": "the error log's last lines", "grastate.dat": "Galera's saved state", "gvwstate.dat": "Galera's last primary view",
	"auto.cnf": "the server's UUID", "core_pattern.txt": "where the kernel writes cores", "dmesg.txt": "the kernel log",
	"journal.txt": "the journal around the core (OOM kills leave no core: look here)", "coredumpctl.txt": "systemd-coredump's record",
	"package.txt": "the installed server package", "build-ids.txt": "build ids of the binary and libraries", "ldd.txt": "the libraries the binary loads",
	"writer.json": "how the live core was written: pause, threads whose registers were synthesized", "host.txt": "the host",
	"core-check.txt": "the core's own check (TRUNCATED when cut)", "core.txt": "where the fatal core landed",
	"proc/fd.txt": "open files and sockets", "proc/task-syscall.txt": "each thread's system call", "proc/status.txt": "process status",
	"proc/limits.txt": "process limits", "proc/maps.txt": "memory map", "proc/coredump_filter.txt": "what the core leaves out",
	"proc/cmdline.txt": "command line", "proc/threads.txt": "threads",
}

func parseCoreBeside(out string) []coreBesideFile {
	var files []coreBesideFile
	for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		sz, p, ok := strings.Cut(ln, "\t")
		if !ok || p == "" {
			continue
		}
		n, _ := strconv.ParseInt(sz, 10, 64)
		f := coreBesideFile{Label: p, Path: p, Bytes: n, Text: coreBesideWhat[p]}
		if f.Text == "" && strings.HasPrefix(p, "options/") {
			f.Text = "option file, secrets masked"
		}
		if f.Text == "" {
			f.Text = path.Base(p)
		}
		f.Text += " · " + humanBytes(float64(n))
		files = append(files, f)
	}
	return files
}

// coreReadWithoutTypes: a result read without types (the reader's "types": false fact) while the
// core has them now (MongoDB's reduced debug file was built since): read again, so mongodb.hang
// joins threads to operations and the verdict loses "types are needed" (re-test N-7).
func coreReadWithoutTypes(run *coreRun, typesNow bool) bool {
	if !typesNow || run == nil || run.env == nil || (run.State != "done" && run.State != "failed" && run.State != "off") {
		return false
	}
	if string(run.env.Facts["types"]) == "false" {
		return true
	}
	for _, n := range run.env.Notes { // results stored before the fact existed
		if strings.HasPrefix(n, "symbols only:") {
			return true
		}
	}
	return false
}

// coreAnalyseRerun: Analyse (and Analyse again) runs a cheap reader that has not run, and any
// reader, cheap or not, that ran and did not read everything: one that failed, answered ok:false
// (no types before the type donor was built, no debug packages before they were installed), or
// read only part of the core (ok with errors: a section that needed a type). One that read the
// core whole is kept.
func coreAnalyseRerun(run *coreRun, cheap bool) bool {
	if run == nil || run.State == "" || run.State == "idle" {
		return cheap
	}
	switch run.State {
	case "queued", "running":
		return false
	case "failed":
		return true
	}
	return run.env == nil || !run.env.OK || len(run.env.Errors) > 0
}

// linuxClientProxy is the proxy a deployed Linux Client's packages go through ("" = none).
func (a *App) linuxClientProxy(stackID int64, nid string) string {
	if a.store == nil {
		return ""
	}
	dep, err := a.store.GetDeployment(stackID, nid)
	if err != nil {
		return ""
	}
	var cfg linuxClientConfig
	if json.Unmarshal(dep.Config, &cfg) != nil {
		return ""
	}
	return lcProxyURL(cfg.UseProxy)
}
