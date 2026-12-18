package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"dbcanvas/internal/clustercadet"
)

// The self-test plays every lab of the content packs (or the ones named) on the linked
// cluster: the preflight, the setup, the checks (which must not all pass yet), the lab's
// solve script, the checks again (which must all pass), the reset, and the preflight once
// more. It is how a pack author proves every lab can be passed and leaves the cluster as it
// found it. Labs from the app wait while it runs.

// ccSelfTestPrefix starts every self-test instance ID, so the sync never takes one for an
// orphan of the app's.
const ccSelfTestPrefix = "ccst"

type ccSelfTestLab struct {
	Lab     string  `json:"lab"`
	Site    string  `json:"site,omitempty"`
	Skill   string  `json:"skill"`
	State   string  `json:"state"` // pending | running | passed | failed
	Stage   string  `json:"stage,omitempty"`
	Error   string  `json:"error,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
}

type ccSelfTest struct {
	Running  bool             `json:"running"`
	Started  time.Time        `json:"started"`
	Finished time.Time        `json:"finished,omitempty"`
	Labs     []*ccSelfTestLab `json:"labs"`
}

var ccSelfTests = struct {
	sync.Mutex
	m map[string]*ccSelfTest
}{m: map[string]*ccSelfTest{}}

func ccSelfTestKey(stackID int64, nodeID string) string { return fmt.Sprintf("%d/%s", stackID, nodeID) }

// ccSelfTestRunning reports whether a self-test is running on the node.
func ccSelfTestRunning(stackID int64, nodeID string) bool {
	ccSelfTests.Lock()
	defer ccSelfTests.Unlock()
	t := ccSelfTests.m[ccSelfTestKey(stackID, nodeID)]
	return t != nil && t.Running
}

func (a *App) clusterCadetNodeFor(w http.ResponseWriter, r *http.Request) (Stack, designDoc, designNode, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return st, designDoc{}, designNode{}, false
	}
	doc := buildDoc(st)
	nid := r.PathValue("nid")
	for _, n := range doc.Nodes {
		if n.ID == nid && n.Type == "clustercadet" {
			return st, doc, n, true
		}
	}
	writeErr(w, http.StatusNotFound, "no Cluster Cadet node "+nid+" in this stack")
	return st, doc, designNode{}, false
}

// handleClusterCadetSelfTest starts a self-test: every lab, or the ones named.
func (a *App) handleClusterCadetSelfTest(w http.ResponseWriter, r *http.Request) {
	st, doc, n, ok := a.clusterCadetNodeFor(w, r)
	if !ok {
		return
	}
	var body struct {
		Labs []string `json:"labs"`
		Seed int64    `json:"seed"`
		// Story self-tests a story: its world, then each site (all, or those named) and
		// each finale step, with the story's names pinned and its evidence read.
		Story string   `json:"story"`
		Sites []string `json:"sites"`
	}
	if r.ContentLength > 0 {
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	dep, err := a.store.GetDeployment(st.ID, n.ID)
	if err != nil || dep.State != DeployRunning {
		writeErr(w, http.StatusConflict, "the Cluster Cadet node is not running")
		return
	}
	var cfg clusterCadetConfig
	json.Unmarshal(dep.Config, &cfg)
	if len(cfg.Active) > 0 {
		writeErr(w, http.StatusConflict, "a lab is on the cluster; finish or give it up first")
		return
	}
	f, linked := clusterCadetLink(doc, n.ID)
	if !linked {
		writeErr(w, http.StatusConflict, "the node is not linked to one Kubeadm Cluster")
		return
	}
	nodes, cl, err := a.clusterCadetResolve(st, doc, f)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	set, _ := clusterCadetPacks()
	if set == nil || len(set.Packs) == 0 {
		writeErr(w, http.StatusConflict, "no content packs")
		return
	}
	if body.Story != "" {
		a.startStorySelfTest(w, st, n.ID, nodes, clustercadet.Cluster{ControlPlane: cl.ControlPlane, Workers: cl.Workers}, set, body.Story, body.Sites, body.Seed)
		return
	}
	var labs []*clustercadet.LabFile
	for _, p := range set.Packs {
		for _, l := range p.Labs {
			labs = append(labs, l)
		}
	}
	sort.Slice(labs, func(i, j int) bool { return labs[i].ID < labs[j].ID })
	if len(body.Labs) > 0 {
		var picked []*clustercadet.LabFile
		for _, id := range body.Labs {
			l, ok := set.Lab(id)
			if !ok {
				writeErr(w, http.StatusBadRequest, "no lab "+id+" in the content packs")
				return
			}
			picked = append(picked, l)
		}
		labs = picked
	}
	key := ccSelfTestKey(st.ID, n.ID)
	ccSelfTests.Lock()
	if t := ccSelfTests.m[key]; t != nil && t.Running {
		ccSelfTests.Unlock()
		writeErr(w, http.StatusConflict, "a self-test is already running")
		return
	}
	t := &ccSelfTest{Running: true, Started: time.Now()}
	for _, l := range labs {
		t.Labs = append(t.Labs, &ccSelfTestLab{Lab: l.ID, Skill: l.Skill, State: "pending"})
	}
	ccSelfTests.m[key] = t
	out := ccSelfTestCopy(t)
	ccSelfTests.Unlock()

	seed := body.Seed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	go a.runClusterCadetSelfTest(st, n.ID, nodes, clustercadet.Cluster{ControlPlane: cl.ControlPlane, Workers: cl.Workers}, labs, t, seed)
	writeJSON(w, http.StatusAccepted, out)
}

func (a *App) handleClusterCadetSelfTestGet(w http.ResponseWriter, r *http.Request) {
	st, _, n, ok := a.clusterCadetNodeFor(w, r)
	if !ok {
		return
	}
	ccSelfTests.Lock()
	t := ccSelfTests.m[ccSelfTestKey(st.ID, n.ID)]
	var out ccSelfTest
	if t != nil {
		out = ccSelfTestCopy(t)
	}
	ccSelfTests.Unlock()
	if t == nil {
		writeErr(w, http.StatusNotFound, "no self-test has run on this node")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func ccSelfTestCopy(t *ccSelfTest) ccSelfTest {
	out := *t
	out.Labs = nil
	for _, l := range t.Labs {
		c := *l
		out.Labs = append(out.Labs, &c)
	}
	return out
}

func (a *App) runClusterCadetSelfTest(st Stack, nodeID string, nodes []clusterCadetNode, cl clustercadet.Cluster, labs []*clustercadet.LabFile, t *ccSelfTest, seed int64) {
	run := ccRunnerFor(st.ID, nodeID)
	cp, _ := ccNode(nodes, "")
	rng := rand.New(rand.NewSource(seed))
	set := func(i int, change func(*ccSelfTestLab)) {
		ccSelfTests.Lock()
		change(t.Labs[i])
		ccSelfTests.Unlock()
	}
	for i, l := range labs {
		start := time.Now()
		set(i, func(x *ccSelfTestLab) { x.State, x.Stage = "running", "preflight" })
		err := a.ccSelfTestOne(st, nodeID, nodes, cp, cl, l, nil, rng.Int63(), run, func(stage string) {
			set(i, func(x *ccSelfTestLab) { x.Stage = stage })
		})
		set(i, func(x *ccSelfTestLab) {
			x.Seconds = time.Since(start).Seconds()
			if err != nil {
				x.State, x.Error = "failed", err.Error()
			} else {
				x.State, x.Stage = "passed", ""
			}
		})
	}
	ccSelfTests.Lock()
	t.Running, t.Finished = false, time.Now()
	ccSelfTests.Unlock()
}

// ccSelfTestOne plays one lab. The instance is reset whatever happens.
func (a *App) ccSelfTestOne(st Stack, nodeID string, nodes []clusterCadetNode, cp clusterCadetNode, cl clustercadet.Cluster, l *clustercadet.LabFile, site *ccSelfTestSite, seed int64, run *ccRunner, stage func(string)) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	health := func(active []string) error {
		out, err := a.ccExec(ctx, cp, clustercadet.HealthScript(active), nil, 60*time.Second)
		if err != nil {
			return err
		}
		if p := clustercadet.ParseHealth(out); len(p) > 0 {
			return fmt.Errorf("the cluster is not healthy: %s", strings.Join(p, "; "))
		}
		return nil
	}
	// A static Pod restarted by the last lab's reset may take a while to be ready again, even
	// when that lab failed: the first preflight is retried for up to two minutes too.
	firstBy := time.Now().Add(2 * time.Minute)
	for {
		herr := health(nil)
		if herr == nil {
			break
		}
		if time.Now().After(firstBy) {
			return herr
		}
		time.Sleep(5 * time.Second)
	}
	inst, err := clustercadet.Draw(l, ccSelfTestPrefix+randHex(4), seed, cl)
	if err != nil {
		return err
	}
	if site != nil {
		inst.Story, inst.Site = site.story, site.site
		if err := inst.Pin(site.pins); err != nil {
			return err
		}
	}
	a.clusterCadetUpdateConfig(st.ID, nodeID, func(c *clusterCadetConfig) { c.Active = append(c.Active, inst) })
	defer func() {
		stage("reset")
		set, _ := clusterCadetPacks()
		a.clusterCadetReset(st, nodeID, nodes, set, inst.ID)
		if err == nil {
			// The namespaces go asynchronously, and a static Pod may take a while to be ready
			// again: the last preflight is retried for up to two minutes.
			stage("preflight after reset")
			deadline := time.Now().Add(2 * time.Minute)
			for {
				herr := health([]string{inst.ID})
				if herr == nil {
					break
				}
				if time.Now().After(deadline) {
					err = fmt.Errorf("after the reset: %v", herr)
					break
				}
				time.Sleep(5 * time.Second)
			}
		}
	}()
	stage("add-ons")
	if set, _ := clusterCadetPacks(); set != nil {
		if err = a.clusterCadetAddons(ctx, cp, nodes, set, l.ID, run); err != nil {
			return err
		}
	}
	stage("setup")
	script, err := clustercadet.SetupScript(l, inst)
	if err != nil {
		return err
	}
	run.labMu.Lock()
	_, err = a.ccExec(ctx, cp, script, []string{"CC_INSTANCE=" + inst.ID}, ccSetupTimeout)
	run.labMu.Unlock()
	if err != nil {
		return fmt.Errorf("setup: %v", err)
	}
	stage("checks before solving")
	checks, err := a.ccRunChecks(ctx, nodes, l, inst)
	if err != nil {
		return err
	}
	if allChecksOK(checks) {
		return fmt.Errorf("every check passes before the lab is solved")
	}
	stage("solve")
	solve, err := clustercadet.SolveScript(l, inst)
	if err != nil {
		return err
	}
	// A solve gets twice the lab's target time, at least 3 and at most 15 minutes (an upgrade
	// takes a while).
	solveFor := 2 * time.Duration(l.TargetTime) * time.Second
	if solveFor < 3*time.Minute {
		solveFor = 3 * time.Minute
	} else if solveFor > 15*time.Minute {
		solveFor = 15 * time.Minute
	}
	if _, err := a.ccExec(ctx, cp, solve, []string{"CC_INSTANCE=" + inst.ID}, solveFor); err != nil {
		return fmt.Errorf("solve: %v", err)
	}
	stage("checks after solving")
	wait := 150 * time.Second
	if l.Scope == "node" {
		wait = 5 * time.Minute
	}
	deadline := time.Now().Add(wait)
	for {
		checks, err = a.ccRunChecks(ctx, nodes, l, inst)
		if err != nil {
			return err
		}
		if allChecksOK(checks) {
			if site != nil {
				stage("evidence")
				set, _ := clusterCadetPacks()
				for id, text := range a.clusterCadetEvidence(ctx, cp, set, cl, inst) {
					if strings.HasPrefix(text, "(could not be read") {
						return fmt.Errorf("evidence %s: %s", id, text)
					}
				}
			}
			return nil
		}
		if time.Now().After(deadline) {
			var bad []string
			for _, c := range checks {
				if !c.OK {
					bad = append(bad, c.Name+" ("+c.Detail+")")
				}
			}
			return fmt.Errorf("after the solve script these checks still fail: %s", strings.Join(bad, "; "))
		}
		time.Sleep(3 * time.Second)
	}
}

func allChecksOK(cs []clustercadet.CheckResult) bool {
	for _, c := range cs {
		if !c.OK {
			return false
		}
	}
	return len(cs) > 0
}

// ccRunChecks runs a lab's checks on the nodes they name.
func (a *App) ccRunChecks(ctx context.Context, nodes []clusterCadetNode, l *clustercadet.LabFile, inst clustercadet.Instance) ([]clustercadet.CheckResult, error) {
	scripts, names, err := clustercadet.CheckScripts(l, inst)
	if err != nil {
		return nil, err
	}
	checks := make([]clustercadet.CheckResult, len(names))
	for i, nm := range names {
		checks[i].Name = nm
		if l.Checks[i].History != nil {
			checks[i].OK = true
		}
	}
	for _, cs := range scripts {
		node, ok := ccNode(nodes, cs.Node)
		if !ok {
			for _, i := range cs.Indexes {
				checks[i].Detail = "no node " + cs.Node + " in the cluster"
			}
			continue
		}
		out, err := a.ccExec(ctx, node, cs.Script, []string{"CC_INSTANCE=" + inst.ID}, 60*time.Second)
		clustercadet.ParseChecks(out, checks)
		if err != nil {
			for _, i := range cs.Indexes {
				if !checks[i].OK && checks[i].Detail == "" {
					checks[i].Detail = err.Error()
				}
			}
		}
	}
	return checks, nil
}

// ccSelfTestSite is a story site under self-test.
type ccSelfTestSite struct {
	story, site string
	pins        map[string]string
}

// startStorySelfTest plants a story's world, then plays each site and finale step: set up
// with the story's names, solved, checked, its evidence read, reset, and the world checked
// whole again.
func (a *App) startStorySelfTest(w http.ResponseWriter, st Stack, nodeID string, nodes []clusterCadetNode, cl clustercadet.Cluster, set *clustercadet.Set, story string, only []string, seed int64) {
	s, ok := set.Story(story)
	if !ok {
		writeErr(w, http.StatusBadRequest, "no story "+story+" in the content packs")
		return
	}
	var ids []string
	for _, si := range s.File.Sites {
		ids = append(ids, si.ID)
	}
	if s.Finale != nil {
		for _, step := range s.Finale.Steps {
			ids = append(ids, step.ID)
		}
	}
	if len(only) > 0 {
		ids = only
	}
	t := &ccSelfTest{Running: true, Started: time.Now()}
	type item struct {
		lab  *clustercadet.LabFile
		site *ccSelfTestSite
	}
	var items []item
	for _, id := range ids {
		l, pins, _, _, err := set.SiteLab(story, id)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		items = append(items, item{l, &ccSelfTestSite{story: story, site: id, pins: pins}})
		t.Labs = append(t.Labs, &ccSelfTestLab{Lab: l.ID, Site: id, Skill: l.Skill, State: "pending"})
	}
	key := ccSelfTestKey(st.ID, nodeID)
	ccSelfTests.Lock()
	if old := ccSelfTests.m[key]; old != nil && old.Running {
		ccSelfTests.Unlock()
		writeErr(w, http.StatusConflict, "a self-test is already running")
		return
	}
	ccSelfTests.m[key] = t
	out := ccSelfTestCopy(t)
	ccSelfTests.Unlock()
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	last := ""
	if n := len(s.World.Stages); n > 0 {
		last = s.World.Stages[n-1].ID
	}
	go func() {
		run := ccRunnerFor(st.ID, nodeID)
		cp, _ := ccNode(nodes, "")
		rng := rand.New(rand.NewSource(seed))
		mark := func(i int, change func(*ccSelfTestLab)) {
			ccSelfTests.Lock()
			change(t.Labs[i])
			ccSelfTests.Unlock()
		}
		world := func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			if last == "" {
				return nil
			}
			if h := a.clusterCadetWorld(ctx, st, nodeID, cp, set, cl, story, last); !h.OK {
				return fmt.Errorf("the world is not whole: %s", strings.Join(h.Problems, "; "))
			}
			return nil
		}
		werr := world()
		for i, it := range items {
			start := time.Now()
			mark(i, func(x *ccSelfTestLab) { x.State, x.Stage = "running", "preflight" })
			err := werr
			if err == nil {
				err = a.ccSelfTestOne(st, nodeID, nodes, cp, cl, it.lab, it.site, rng.Int63(), run, func(stage string) {
					mark(i, func(x *ccSelfTestLab) { x.Stage = stage })
				})
			}
			if err == nil {
				mark(i, func(x *ccSelfTestLab) { x.Stage = "world after reset" })
				err = world()
			}
			mark(i, func(x *ccSelfTestLab) {
				x.Seconds = time.Since(start).Seconds()
				if err != nil {
					x.State, x.Error = "failed", err.Error()
				} else {
					x.State, x.Stage = "passed", ""
				}
			})
		}
		ccSelfTests.Lock()
		t.Running, t.Finished = false, time.Now()
		ccSelfTests.Unlock()
	}()
	writeJSON(w, http.StatusAccepted, out)
}
