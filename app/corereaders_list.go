package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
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
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Engine   string        `json:"engine"`
	Product  string        `json:"product"`
	Version  string        `json:"version,omitempty"`
	Build    string        `json:"build,omitempty"`
	Size     int64         `json:"size"`
	Signal   string        `json:"signal,omitempty"`
	Node     string        `json:"node"`
	StackID  int64         `json:"stackId"`
	NodeID   string        `json:"nodeId"`
	NodeKind string        `json:"nodeKind"` // vm | container: the analysis client's
	How      string        `json:"how"`      // crash | live
	At       string        `json:"at,omitempty"`
	Binary   string        `json:"binary,omitempty"`
	State    string        `json:"state"` // new | preparing | ready | limited | failed
	Steps    []coreStepOut `json:"steps,omitempty"`
	Progress *int          `json:"progress,omitempty"` // 0–100 while preparing
	Why      string        `json:"why,omitempty"`      // why it failed
	Warnings []string      `json:"warnings,omitempty"`
	Verdict  *coreListVerd `json:"verdict,omitempty"`
	Readers  coreListCount `json:"readers"`
	// What today's listing says about the core, for the old page's checks.
	BuildIDMatch bool     `json:"buildIdMatch"`
	Missing      []string `json:"missing"`
	Note         string   `json:"note,omitempty"`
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
			}
		}
	}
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
			for _, c := range cores {
				e := coreListEntryOf(reg, tgt, c)
				mu.Lock()
				out = append(out, e)
				mu.Unlock()
			}
		}(tgt)
	}
	wg.Wait()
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
		Binary: tgt.Binary, BuildIDMatch: c.BuildIDMatch, Missing: c.Missing, Note: c.Note}
	if e.Missing == nil {
		e.Missing = []string{}
	}
	if isLimaID(tgt.ContainerID) {
		e.NodeKind = "vm"
	}
	if strings.TrimSpace(c.Signal) == "" {
		e.How = "live"
	}
	cs := coreStateFor(id, tgt.BuildID)
	if reg != nil {
		for _, rd := range reg.Readers {
			if !rd.Hidden && rd.applies(tgt.Product) {
				e.Readers.Total++
			}
		}
	}
	envs := cs.envelopes()
	e.Readers.Done = len(envs)
	e.State, e.Steps, e.Progress, e.Why, e.Warnings = corePrepView(tgt, c.Name, len(envs))
	if len(envs) > 0 {
		v := buildCoreVerdict(coreVerdictInput{Envs: envs, Engine: e.Engine})
		e.Verdict = &coreListVerd{Class: v.Class, Line: v.Headline}
	}
	return e
}
