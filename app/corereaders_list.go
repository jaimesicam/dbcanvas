package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// corereaders_list.go — GET /api/gdb/cores: every core on every analysis client of the caller's
// stacks, with what the readers have said about each so far.
//
// Each entry's `id` is the {core} of /api/gdb/cores/{core}/… (<stackId>~<nodeId>~<core file>).
// Every core listed is in an analysis client's mounted directory. Its state is the preparation's
// (coreanalyse.go): "new" until Analyse runs (or the readers have read it), then "preparing" with
// steps and progress, then "ready", "limited" or "failed". `nodes` are the nodes a core can be
// taken of.

type coreListEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// File is the core's own file name when the analysis client knows it by another (Name),
	// because a core of that name is there already.
	File     string `json:"file,omitempty"`
	Engine   string `json:"engine"`
	Product  string `json:"product"`
	Version  string `json:"version,omitempty"`
	Build    string `json:"build,omitempty"`
	Size     int64  `json:"size"`
	Signal   string `json:"signal,omitempty"`
	Node     string `json:"node"`
	StackID  int64  `json:"stackId"`
	NodeID   string `json:"nodeId"`
	NodeKind string `json:"nodeKind"` // vm | container: the analysis client's
	// Client is "hidden" for a core read on the stack's hidden analysis client (corehelper.go):
	// Node is then the node the core came from.
	Client string `json:"client,omitempty"`
	// SourceID is that node's id, so that a statement read from the core opens on it.
	SourceID string        `json:"sourceId,omitempty"`
	How      string        `json:"how"` // live | abort | crash
	At       string        `json:"at,omitempty"`
	Binary   string        `json:"binary,omitempty"`
	State    string        `json:"state"` // new | preparing | ready | limited | failed
	Steps    []coreStepOut `json:"steps,omitempty"`
	Progress *int          `json:"progress,omitempty"` // 0–100 while preparing
	Why      string        `json:"why,omitempty"`      // why it failed
	Warnings []string      `json:"warnings,omitempty"`
	Verdict  *coreListVerd `json:"verdict,omitempty"`
	Readers  coreListCount `json:"readers"`
	// Types: the readers that need types get them (MongoDB: the reduced debug file is built).
	Types bool `json:"types,omitempty"`
	// TakenBy: the Query Runner run that took this core, when one did (coreqrlink.go).
	TakenBy *coreQRLink `json:"takenBy,omitempty"`
	// What today's listing says about the core, for the old page's checks.
	BuildIDMatch bool `json:"buildIdMatch"`
	// OtherBuild: both build ids are known and differ. Without the program's own, as while its client
	// is still being set up, nothing is known about it.
	OtherBuild bool `json:"otherBuild,omitempty"`
	// dir is the host directory of a core on a hidden analysis client (corehelper.go).
	dir     string
	Missing []string `json:"missing"`
	Note    string   `json:"note,omitempty"`
	// Upload: the upload the core came from (coreupload.go); how is then "uploaded".
	Upload *coreUploadRef `json:"upload,omitempty"`
	// Galera: a core of a Galera member (PXC, or a Galera reader read it), and Cluster its
	// cluster's UUID once galera.state has read it: Compare members lists the cores of the same
	// cluster, on whichever analysis client each is.
	Galera  bool   `json:"galera,omitempty"`
	Cluster string `json:"cluster,omitempty"`
}

type coreListVerd struct {
	Class string `json:"class"`
	Line  string `json:"line"`
}

type coreListCount struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// GET /api/gdb/cores
func (a *App) handleCoreList(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var tgts []gdbTarget
	visibleDirs := map[string]bool{}
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		var doc designDoc
		if json.Unmarshal(st.Design, &doc) != nil {
			continue
		}
		for _, n := range doc.Nodes {
			if n.Type != "linuxclient" || !n.GDBEnabled {
				continue
			}
			if tgt, err := a.gdbResolveTarget(st, n); err == nil {
				tgts = append(tgts, tgt)
				visibleDirs[path.Clean(n.GDBCoreDir)] = true
			}
		}
	}
	// The hidden analysis clients Analyse built (corehelper.go).
	tgts = append(tgts, a.coreHelperTargets()...)
	reg, _ := coreReaders()
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		out    = []coreListEntry{}
		errs   = []string{}
		listed = make(chan struct{}, 4) // at most four nodes listed at once
	)
	for _, tgt := range tgts {
		wg.Add(1)
		go func(tgt gdbTarget) {
			defer wg.Done()
			listed <- struct{}{}
			defer func() { <-listed }()
			ctx, cancel := context.WithTimeout(withEngine(r.Context(), a.depEngine(Stack{ID: tgt.StackID}, tgt.NodeID)), 60*time.Second)
			defer cancel()
			cores, err := a.gdbListCores(ctx, tgt.ContainerID, tgt.BuildID)
			if err != nil {
				mu.Lock()
				errs = append(errs, tgt.Label+": "+err.Error())
				mu.Unlock()
				return
			}
			a.coreTakeRecordsLoad(ctx, tgt) // the abort takes' records beside the cores on this client
			for _, c := range cores {
				var rec coreCollected
				if tgt.Hidden {
					// A Linux Client the user added for this core's directory reads it instead.
					if rec, _ = coreHelperRecord(tgt.StackID, tgt.NodeID, c.Name); rec.CoreDir != "" && visibleDirs[path.Clean(rec.CoreDir)] {
						continue
					}
				}
				e := coreListEntryOf(reg, tgt, c)
				if tgt.Hidden {
					e.Client = "hidden"
					if rec.CoreDir != "" {
						e.dir = path.Clean(rec.CoreDir)
					}
					if src := firstNonEmpty(rec.SourceLabel, rec.SourceNode); src != "" {
						e.Node, e.SourceID = src, rec.SourceNode
					}
				}
				mu.Lock()
				out = append(out, e)
				mu.Unlock()
			}
		}(tgt)
	}
	wg.Wait()
	// Cores collected (or uploaded) that no client lists yet: Analyse builds the hidden client.
	seen := map[string]bool{}
	for _, e := range out {
		seen[e.ID] = true
	}
	out = append(out, a.coreHelperPendingEntries(reg, seen, visibleDirs)...)
	out = coreUploadEntries(out, tgts, reg)
	for i := range out {
		if up := out[i].Upload; up != nil && up.Build != nil {
			f := a.coreFitNow(r.Context(), *up.Build)
			up.Fit = &f
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		return out[i].ID < out[j].ID
	})
	resp := map[string]any{"cores": out, "nodes": a.coreTakeNodes()}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

func coreListEntryOf(reg *coreRegistry, tgt gdbTarget, c gdbCore) coreListEntry {
	id := coreID{StackID: tgt.StackID, NodeID: tgt.NodeID, Core: c.Name}
	e := coreListEntry{ID: id.String(), Name: c.Name, Engine: coreEngineOf(tgt.Product), Product: tgt.Product,
		Version: tgt.Version, Build: c.BuildID, Size: c.Size, Signal: c.Signal, Node: tgt.Label,
		StackID: tgt.StackID, NodeID: tgt.NodeID, NodeKind: "container", How: "crash", At: c.Modified,
		Binary: tgt.Binary, BuildIDMatch: c.BuildIDMatch, Missing: c.Missing, Note: c.Note,
		OtherBuild: c.BuildID != "" && tgt.BuildID != "" && !c.BuildIDMatch}
	if e.Missing == nil {
		e.Missing = []string{}
	}
	dir, file := coreFileOf(tgt, c.Name)
	if file != c.Name {
		e.File = file
	}
	e.TakenBy = coreQRLinkFor(dir, file)
	if isLimaID(tgt.ContainerID) {
		e.NodeKind = "vm"
	}
	cs := coreStateFor(id, tgt.BuildID)
	envs := cs.envelopes()
	e.How, e.At = coreHowAndAt(file, c.Signal, c.Modified, c.WriterAt, envs)
	take := coreTakeRecordFor(tgt, c.Name)
	if take.isAbort() {
		e.How = "abort" // DBCanvas sent the SIGABRT (its record beside the core), whatever the core says
	} else if e.TakenBy != nil && e.TakenBy.Source == coreLinkCrash {
		e.How = "crash" // caught by the armed watch (corearm.go): an assertion's SIGABRT is a crash too
	} else if e.How == "" && e.TakenBy != nil && (e.TakenBy.Kind == "live" || e.TakenBy.Kind == "gcore") {
		e.How = "live"
	}
	if strings.TrimSpace(e.Signal) == "" {
		e.Signal = coreSignalOf(envs) // the listing reads none for a collected abort core (MongoDB test)
	}
	e.Readers.Done = len(envs)
	if reg != nil {
		counted := map[string]bool{}
		for _, rd := range reg.Readers {
			if !rd.Hidden && rd.applies(tgt.Product) {
				e.Readers.Total++
				counted[rd.ID] = true
			}
		}
		// done counts the same readers as total: a hidden one (core facts) or one of another
		// engine is not "19 of 18" (MySQL re-test 4)
		e.Readers.Done = 0
		for _, env := range envs {
			if env != nil && counted[env.Reader] {
				e.Readers.Done++
			}
		}
	}
	for _, env := range envs {
		if env != nil && strings.HasPrefix(env.Reader, "galera.") {
			e.Galera = true
			break
		}
	}
	e.Galera = e.Galera || tgt.Product == "pxc"
	if e.Galera && len(envs) > 0 {
		e.Cluster = coreMemberOf(coreCompareInput{Envs: envs}).UUID
	}
	e.State, e.Steps, e.Progress, e.Why, e.Warnings = corePrepView(tgt, c.Name, len(envs))
	e.Types = !coreGDBOptsFor(tgt, c.Name).SymbolsOnly
	if len(envs) > 0 {
		v := buildCoreVerdict(coreVerdictInput{Envs: envs, Engine: e.Engine, Take: take})
		e.Verdict = &coreListVerd{Class: v.Class, Line: v.Headline}
	}
	return e
}

// coreSDCName: systemd-coredump's file name, core.<comm>.<uid>.<boot id>.<pid>.<usec>[.zst…].
var coreSDCName = regexp.MustCompile(`^core\.[^/]*\.\d+\.[0-9a-f]{32}\.(\d+)\.(\d{13,17})(?:\.(?:zst|lz4|xz|gz))?$`)

// coreHowAndAt says how a core was written (live | abort | crash) and when, from the best
// source there is: the readers (the writer's note, the signal), the systemd-coredump name, then
// the listing's signal and the file's mtime (on a collected copy, the time it was copied).
// writerAt is the core writer's clock from writer.json beside the core (B14): the time and "live"
// before any reader has run.
func coreHowAndAt(name, signal, modified, writerAt string, envs []*coreEnvelope) (how, at string) {
	at = modified
	if writerAt != "" {
		at = writerAt
	}
	facts := mergeCoreFacts(envs)
	var w struct {
		At float64 `json:"at"`
	}
	_, byWriter := facts["writer"]
	if byWriter && facts["writer"].into(&w) && w.At > 0 {
		at = time.UnixMilli(int64(w.At * 1000)).UTC().Format(time.RFC3339)
	}
	if m := coreSDCName.FindStringSubmatch(name); m != nil {
		if us, err := strconv.ParseInt(m[2], 10, 64); err == nil {
			for us > 1e17 {
				us /= 10
			}
			for us < 1e15 {
				us *= 10
			}
			at = time.UnixMicro(us).UTC().Format(time.RFC3339)
		}
	}
	var sf coreSignalFact
	realSig := false
	for _, e := range envs {
		if e != nil && len(e.Facts["signal"]) > 0 && json.Unmarshal(e.Facts["signal"], &sf) == nil && coreRealSignal(sf) {
			realSig = true
			break
		}
	}
	sigName := strings.ToUpper(sf.Name)
	if sigName == "" {
		sigName = coreSignalNames[sf.No]
	}
	switch {
	case byWriter || facts["kind_hint"].str() == "snapshot" || (writerAt != "" && !realSig):
		return "live", at
	case realSig && sigName == "SIGABRT":
		return "abort", at
	case realSig:
		return "crash", at
	case strings.Contains(strings.ToUpper(signal), "ABRT") || strings.TrimSpace(signal) == "6":
		return "abort", at
	case strings.TrimSpace(signal) != "" || coreSDCName.MatchString(name):
		return "crash", at
	case len(envs) == 0:
		return "", at // nothing has read it, and nothing beside it says: a crash core looks the same
	}
	return "live", at
}

// coreSignalOf is the signal the readers read ("SIGABRT"), or "".
func coreSignalOf(envs []*coreEnvelope) string {
	for _, e := range envs {
		var sf coreSignalFact
		if e != nil && len(e.Facts["signal"]) > 0 && json.Unmarshal(e.Facts["signal"], &sf) == nil && coreRealSignal(sf) {
			if n := strings.ToUpper(sf.Name); n != "" {
				return n
			}
			return coreSignalNames[sf.No]
		}
	}
	return ""
}
