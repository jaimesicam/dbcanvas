package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"dbcanvas/internal/clustercadet"
)

// DBCanvas and the Cluster Cadet app talk in one direction: every clusterCadetSyncEvery,
// DBCanvas posts what it knows (the cluster, the packs' hash, finished lab work, what it has
// saved) to the app's /api/dbcanvas/sync, and the app answers with what it wants done next,
// its progress and its events. Lab work runs in the background; its result goes out on later
// syncs until the app acknowledges it.
const (
	clusterCadetSyncEvery = 2 * time.Second
	clusterCadetSyncSoon  = 500 * time.Millisecond
)

// ccAction is one piece of work the app asks for.
type ccAction struct {
	ID       string `json:"id"`
	Op       string `json:"op"` // health | setup | check | reset | repair | world | actor | audit | cleanup
	Lab      string `json:"lab,omitempty"`
	Seed     int64  `json:"seed,omitempty"`
	Instance string `json:"instance,omitempty"`
	// Story and Site set a lab up as a story site; Stage is the world stage a world action
	// plants, Seq the actor sequence an actor action runs.
	Story string `json:"story,omitempty"`
	Site  string `json:"site,omitempty"`
	Stage string `json:"stage,omitempty"`
	Seq   string `json:"seq,omitempty"`
	// Checks limits a check to these checks (1-based), for "Check this step".
	Checks []int `json:"checks,omitempty"`
	// Context is the kubeconfig context a rush ticket works in (ccRushContextScript).
	Context string `json:"context,omitempty"`
}

// ccResult is the state of one action, sent until the app acknowledges it.
type ccResult struct {
	ID     string                     `json:"id"`
	Op     string                     `json:"op"`
	Done   bool                       `json:"done"`
	OK     bool                       `json:"ok"`
	Error  string                     `json:"error,omitempty"`
	Lab    *clustercadet.View         `json:"lab,omitempty"`
	Checks []clustercadet.CheckResult `json:"checks,omitempty"`
	// Seen is, per operation a step expects, whether Kubernetes States saw it. One it cannot
	// tell, because nobody has the cluster open there, is left out.
	Seen   map[string]bool `json:"seen,omitempty"`
	Health *ccHealth       `json:"health,omitempty"`
	// Evidence is what a story site's evidence scripts read, by evidence ID, when its checks
	// pass; Actor is an actor sequence's requests; Lines are audit lines.
	Evidence map[string]string `json:"evidence,omitempty"`
	Actor    []ccActorStep     `json:"actor,omitempty"`
	Lines    []string          `json:"lines,omitempty"`
}

// ccActorStep is one request the story's actor made, and whether it was allowed.
type ccActorStep struct {
	Verb    string `json:"verb"`
	Object  string `json:"object"`
	Allowed bool   `json:"allowed"`
	Output  string `json:"output,omitempty"`
	At      string `json:"at"`
}

type ccHealth struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
}

type ccStackRef struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Frame string `json:"frame"`
}

// ccSyncRequest is what DBCanvas posts to the app.
type ccSyncRequest struct {
	Stack         ccStackRef            `json:"stack"`
	Nodes         []clusterCadetNode    `json:"nodes"`
	Cluster       clusterCadetCluster   `json:"cluster"`
	CatalogHash   string                `json:"catalogHash"`
	Catalog       *clustercadet.Catalog `json:"catalog,omitempty"`
	CatalogErrors []string              `json:"catalogErrors,omitempty"`
	Progress      json.RawMessage       `json:"progress,omitempty"`
	ProgressError string                `json:"progressError,omitempty"`
	ProgressRev   int64                 `json:"progressRev"`
	EventsAck     int64                 `json:"eventsAck"`
	TZOffset      int                   `json:"tzOffset"`
	Results       []ccResult            `json:"results"`
}

// ccSyncResponse is what the app answers.
type ccSyncResponse struct {
	Actions      []ccAction        `json:"actions"`
	Ack          []string          `json:"ack"`
	NeedCatalog  bool              `json:"needCatalog"`
	NeedProgress bool              `json:"needProgress"`
	Progress     json.RawMessage   `json:"progress,omitempty"`
	ProgressRev  int64             `json:"progressRev,omitempty"`
	Events       []json.RawMessage `json:"events,omitempty"`
	// Active is every lab instance the app still owns; null while it has not loaded its
	// progress, when it cannot know.
	Active []string `json:"active"`
	Soon   bool     `json:"soon,omitempty"`
}

// ccRunner is DBCanvas's side of one Cluster Cadet node.
type ccRunner struct {
	mu        sync.Mutex
	inflight  map[string]bool
	results   map[string]ccResult
	finished  map[string]time.Time
	eventsAck int64
	progErr   string
	// cfgMu serialises changes to the deployment record (Active); labMu lets one lab
	// script run on the cluster at a time.
	cfgMu sync.Mutex
	labMu sync.Mutex
}

var ccRunners = struct {
	sync.Mutex
	m map[string]*ccRunner
}{m: map[string]*ccRunner{}}

// ccResetTimeout bounds one lab's reset script.
const ccResetTimeout = 8 * time.Minute

// ccSetupTimeout bounds a lab's setup. VM nodes restart agents (Cilium, Falco) slower than
// container nodes, so a setup that changes a node-wide agent gets a few minutes.
const ccSetupTimeout = 6 * time.Minute

func ccRunnerFor(stackID int64, nodeID string) *ccRunner {
	key := fmt.Sprintf("%d/%s", stackID, nodeID)
	ccRunners.Lock()
	defer ccRunners.Unlock()
	r, ok := ccRunners.m[key]
	if !ok {
		r = &ccRunner{inflight: map[string]bool{}, results: map[string]ccResult{}, finished: map[string]time.Time{}}
		ccRunners.m[key] = r
	}
	return r
}

func (r *ccRunner) put(res ccResult) {
	r.mu.Lock()
	r.results[res.ID] = res
	if res.Done {
		delete(r.inflight, res.ID)
	}
	r.mu.Unlock()
}

func (a *App) startClusterCadetSync() {
	go func() {
		for {
			wait := clusterCadetSyncEvery
			if a.clusterCadetPass(context.Background()) {
				wait = clusterCadetSyncSoon
			}
			time.Sleep(wait)
		}
	}()
}

// clusterCadetPass syncs every running Cluster Cadet node once.
func (a *App) clusterCadetPass(ctx context.Context) (soon bool) {
	stacks, err := a.store.ListStacks()
	if err != nil {
		return false
	}
	for _, sum := range stacks {
		if sum.Status != StackDeployed {
			continue
		}
		st, err := a.store.GetStack(sum.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		for _, n := range doc.Nodes {
			if n.Type != "clustercadet" {
				continue
			}
			dep, err := a.store.GetDeployment(st.ID, n.ID)
			if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
				continue
			}
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			if a.syncClusterCadet(c, st, doc, n, dep) {
				soon = true
			}
			cancel()
		}
	}
	return soon
}

func (a *App) syncClusterCadet(ctx context.Context, st Stack, doc designDoc, n designNode, dep Deployment) (soon bool) {
	var cfg clusterCadetConfig
	if json.Unmarshal(dep.Config, &cfg) != nil {
		return
	}
	run := ccRunnerFor(st.ID, n.ID)
	store, err := clusterCadetStore(cfg.Profile)
	if err != nil {
		log.Printf("stack %d: Cluster Cadet %s: %v", st.ID, n.Label, err)
		return
	}
	f, linked := clusterCadetLink(doc, n.ID)
	set, packErrs := clusterCadetPacks()
	cat, hash := set.Catalog()

	_, offset := time.Now().Zone()
	req := ccSyncRequest{Stack: ccStackRef{ID: st.ID, Name: st.Name, Frame: f.Label}, CatalogHash: hash,
		ProgressRev: store.Rev(), TZOffset: offset, Results: []ccResult{}}
	for _, e := range packErrs {
		req.CatalogErrors = append(req.CatalogErrors, e.Error())
	}
	var nodes []clusterCadetNode
	if linked {
		nodes, req.Cluster, err = a.clusterCadetResolve(st, doc, f)
		if err != nil {
			req.Cluster.Error = err.Error()
		}
	} else {
		req.Cluster.Error = "Cluster Cadet is not linked to a Kubeadm Cluster"
	}
	// A self-test changes the cluster on its own; a lab at the same time would collide with it.
	selfTest := ccSelfTestRunning(st.ID, n.ID)
	if selfTest && req.Cluster.Error == "" {
		req.Cluster.Error = "a self-test is running on the cluster; labs wait until it finishes"
	}
	if linked && req.Cluster.Error == "" {
		req.Cluster.Capabilities, req.Cluster.Probed = a.clusterCadetCapabilities(st.ID, nodes, req.Cluster.CNI)
	}
	req.Nodes = nodes
	run.mu.Lock()
	req.EventsAck = run.eventsAck
	for _, r := range run.results {
		req.Results = append(req.Results, r)
	}
	run.mu.Unlock()

	var sec clusterCadetSecrets
	json.Unmarshal(dep.Secrets, &sec)
	resp, err := a.clusterCadetCall(ctx, st, dep.ContainerID, sec.Token, req)
	if err == nil && (resp.NeedCatalog || resp.NeedProgress) {
		if resp.NeedCatalog {
			req.Catalog = cat
		}
		if resp.NeedProgress {
			raw, _, lerr := store.Load()
			req.Progress = raw
			if lerr != nil {
				req.ProgressError = lerr.Error()
			}
			req.ProgressRev = store.Rev()
		}
		resp, err = a.clusterCadetCall(ctx, st, dep.ContainerID, sec.Token, req)
	}
	if err != nil {
		return
	}
	soon = resp.Soon
	// Progress and events first: they are the learner's.
	if len(resp.Progress) > 0 {
		if err := store.Save(resp.Progress, resp.ProgressRev); err != nil {
			log.Printf("stack %d: Cluster Cadet %s: saving progress: %v", st.ID, n.Label, err)
		}
	}
	if len(resp.Events) > 0 {
		if max, err := store.AppendEvents(resp.Events); err != nil {
			log.Printf("stack %d: Cluster Cadet %s: writing attempts.jsonl: %v", st.ID, n.Label, err)
		} else if max > 0 {
			run.mu.Lock()
			if max > run.eventsAck {
				run.eventsAck = max
			}
			run.mu.Unlock()
		}
	}

	run.mu.Lock()
	for _, id := range resp.Ack {
		if res, ok := run.results[id]; ok && res.Done {
			delete(run.results, id)
			run.finished[id] = time.Now()
		}
	}
	for id, at := range run.finished {
		if time.Since(at) > 15*time.Minute {
			delete(run.finished, id)
		}
	}
	var todo []ccAction
	for _, act := range resp.Actions {
		if run.inflight[act.ID] {
			continue
		}
		if _, done := run.finished[act.ID]; done {
			continue
		}
		if _, have := run.results[act.ID]; have {
			continue
		}
		run.inflight[act.ID] = true
		todo = append(todo, act)
	}
	run.mu.Unlock()

	// Labs the app no longer owns (it restarted, or the learner closed it) are reset; a
	// self-test's own labs too, once no self-test runs (DBCanvas restarted during one).
	if linked && resp.Active != nil && (req.Cluster.Error == "" || selfTest) {
		owned := map[string]bool{}
		for _, id := range resp.Active {
			owned[id] = true
		}
		for _, inst := range cfg.Active {
			if !owned[inst.ID] && !(strings.HasPrefix(inst.ID, ccSelfTestPrefix) && ccSelfTestRunning(st.ID, n.ID)) {
				go a.clusterCadetReset(st, n.ID, nodes, set, inst.ID)
			}
		}
	}
	if !linked || req.Cluster.Error != "" || set == nil {
		for _, act := range todo {
			run.put(ccResult{ID: act.ID, Op: act.Op, Done: true, Error: firstNonEmpty(req.Cluster.Error, "no content packs")})
		}
		return
	}
	cl := clustercadet.Cluster{ControlPlane: req.Cluster.ControlPlane, Workers: req.Cluster.Workers}
	for _, act := range todo {
		act := act
		go a.clusterCadetDo(st, n.ID, set, nodes, cl, act, run)
	}
	return
}

func (a *App) clusterCadetCall(ctx context.Context, st Stack, containerID, token string, req ccSyncRequest) (ccSyncResponse, error) {
	var out ccSyncResponse
	eng := a.dialEngine(st.ID, containerID)
	ip, err := eng.ContainerIP(ctx, containerID, networkName(st.ID))
	if err != nil || ip == "" {
		return out, fmt.Errorf("the app has no address on the stack network")
	}
	body, _ := json.Marshal(req)
	url := "http://" + net.JoinHostPort(ip, strconv.Itoa(clusterCadetPort)) + "/api/dbcanvas/sync"
	hreq, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("X-Cluster-Cadet-Token", token)
	resp, err := a.stackHTTPClient(st.ID, containerID, 10*time.Second).Do(hreq)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return out, fmt.Errorf("sync answered %d", resp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, clustercadet.MaxProgress+(16<<20))).Decode(&out)
	return out, err
}

// clusterCadetUpdateConfig changes the node's deployment record under the runner's lock.
func (a *App) clusterCadetUpdateConfig(stackID int64, nodeID string, change func(*clusterCadetConfig)) {
	run := ccRunnerFor(stackID, nodeID)
	run.cfgMu.Lock()
	defer run.cfgMu.Unlock()
	dep, err := a.store.GetDeployment(stackID, nodeID)
	if err != nil {
		return
	}
	var cfg clusterCadetConfig
	if json.Unmarshal(dep.Config, &cfg) != nil {
		return
	}
	change(&cfg)
	dep.Config = mustJSON(cfg)
	a.store.UpsertDeployment(dep)
}

func (a *App) clusterCadetInstance(stackID int64, nodeID, id string) (clustercadet.Instance, bool) {
	dep, err := a.store.GetDeployment(stackID, nodeID)
	if err != nil {
		return clustercadet.Instance{}, false
	}
	var cfg clusterCadetConfig
	json.Unmarshal(dep.Config, &cfg)
	for _, inst := range cfg.Active {
		if inst.ID == id {
			return inst, true
		}
	}
	return clustercadet.Instance{}, false
}

// ---------------------------------------------------------------- running scripts

// ccExec runs a script as root on one node, bounded by timeout. stderr's last lines are
// the error when it fails.
func (a *App) ccExec(ctx context.Context, node clusterCadetNode, script string, env []string, timeout time.Duration) (string, error) {
	secs := int(timeout.Seconds())
	if secs < 5 {
		secs = 5
	}
	cctx, cancel := context.WithTimeout(ctx, timeout+15*time.Second)
	defer cancel()
	res, err := a.engCtx(cctx).Exec(cctx, node.id, []string{"timeout", "-k", "5", strconv.Itoa(secs), "bash", "-c", script}, env)
	if err != nil {
		return "", err
	}
	if res.Code == 124 {
		return res.Stdout, fmt.Errorf("timed out after %ds", secs)
	}
	if res.Code != 0 {
		return res.Stdout, fmt.Errorf("%s", ccLastLines(firstNonEmpty(res.Stderr, res.Stdout, "exit "+strconv.Itoa(res.Code)), 3))
	}
	return res.Stdout, nil
}

func ccLastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}

func ccNode(nodes []clusterCadetNode, host string) (clusterCadetNode, bool) {
	for _, n := range nodes {
		if host == "" && n.Role == "control-plane" || host != "" && n.Host == host {
			return n, true
		}
	}
	return clusterCadetNode{}, false
}

// clusterCadetDo runs one action and records its result.
func (a *App) clusterCadetDo(st Stack, nodeID string, set *clustercadet.Set, nodes []clusterCadetNode, cl clustercadet.Cluster, act ccAction, run *ccRunner) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	res := ccResult{ID: act.ID, Op: act.Op, Done: true}
	cp, ok := ccNode(nodes, "")
	if !ok {
		res.Error = "the cluster has no control plane"
		run.put(res)
		return
	}
	switch act.Op {
	case "health":
		dep, _ := a.store.GetDeployment(st.ID, nodeID)
		var cfg clusterCadetConfig
		json.Unmarshal(dep.Config, &cfg)
		var active []string
		for _, inst := range cfg.Active {
			active = append(active, inst.ID)
		}
		h := a.clusterCadetHealth(ctx, cp, active)
		if h.OK {
			// The first healthy cluster is the one Reset to base goes back to.
			a.clusterCadetBaseline(ctx, st, nodeID, nodes)
		}
		res.OK, res.Health = h.OK, h
	case "repair":
		var h *ccHealth
		switch act.Lab {
		case "base":
			h = a.clusterCadetResetBase(ctx, st, nodeID, nodes, set)
		case "reinit":
			rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Minute)
			h = a.clusterCadetReinit(rctx, st, nodeID, nodes, set)
			rcancel()
		default:
			res.Error = "unknown repair " + act.Lab
		}
		if h != nil {
			res.OK, res.Health = h.OK, h
		}
	case "setup":
		l, found := set.Lab(act.Lab)
		var pins map[string]string
		var siteTask, siteTitle string
		if act.Site != "" {
			var err error
			l, pins, siteTask, siteTitle, err = set.SiteLab(act.Story, act.Site)
			found = err == nil
			if err != nil {
				res.Error = err.Error()
				break
			}
		}
		if !found {
			res.Error = "no lab " + act.Lab + " in the content packs"
			break
		}
		inst, err := clustercadet.Draw(l, act.Instance, act.Seed, cl)
		if err != nil {
			res.Error = err.Error()
			break
		}
		if act.Site != "" {
			inst.Story, inst.Site = act.Story, act.Site
			if err := inst.Pin(pins); err != nil {
				res.Error = err.Error()
				break
			}
		}
		inst.At = time.Now().UnixMilli()
		view, err := clustercadet.ViewOf(l, inst)
		if err != nil {
			res.Error = err.Error()
			break
		}
		if siteTask != "" {
			if t, err := inst.Render(siteTask); err == nil {
				view.Task = t
			}
		}
		if siteTitle != "" {
			view.Title = siteTitle
		}
		script, err := clustercadet.SetupScript(l, inst)
		if err != nil {
			res.Error = err.Error()
			break
		}
		// The skill's add-ons first: checked, and installed when missing.
		if err := a.clusterCadetAddons(ctx, cp, nodes, set, l.ID, run); err != nil {
			res.Error = err.Error()
			break
		}
		if act.Context != "" && ccRushContextRE.MatchString(act.Context) {
			ns := "default"
			if len(l.Namespaces) > 0 {
				if r, err := inst.Render(l.Namespaces[0]); err == nil && r != "" {
					ns = r
				}
			}
			script = ccRushContextScript(act.Context, ns) + script
		}
		// Recorded before anything runs, so a half-done setup is still reset.
		a.clusterCadetUpdateConfig(st.ID, nodeID, func(c *clusterCadetConfig) { c.Active = append(c.Active, inst) })
		run.labMu.Lock()
		_, err = a.ccExec(ctx, cp, script, []string{"CC_INSTANCE=" + inst.ID}, ccSetupTimeout)
		run.labMu.Unlock()
		if err != nil {
			res.Error = "setting up the lab failed: " + err.Error()
			break
		}
		res.OK, res.Lab = true, view
	case "check":
		inst, found := a.clusterCadetInstance(st.ID, nodeID, act.Instance)
		l, lfound := set.Lab(inst.Lab)
		if !found || !lfound {
			res.Error = "that lab is no longer on the cluster"
			break
		}
		run := l
		if len(act.Checks) > 0 {
			// "Check this step": only the step's checks, in their own order.
			sub := *l
			sub.Checks = nil
			for _, n := range act.Checks {
				if n >= 1 && n <= len(l.Checks) {
					sub.Checks = append(sub.Checks, l.Checks[n-1])
				}
			}
			if len(sub.Checks) > 0 {
				run = &sub
			}
		}
		checks, err := a.ccRunChecks(ctx, nodes, run, inst)
		if err != nil {
			res.Error = err.Error()
			break
		}
		res.Checks = checks
		dep, _ := a.store.GetDeployment(st.ID, nodeID)
		var cfg clusterCadetConfig
		json.Unmarshal(dep.Config, &cfg)
		res.Seen = k8sLabSeen(fmt.Sprintf("live:%d/%s", st.ID, cfg.Frame), clustercadet.Expected(l, inst), inst.At)
		res.OK = true
		for _, c := range checks {
			if !c.OK {
				res.OK = false
			}
		}
		// A story site that passes is read for its evidence before it is reset.
		if res.OK && inst.Site != "" && len(act.Checks) == 0 {
			res.Evidence = a.clusterCadetEvidence(ctx, cp, set, cl, inst)
		}
	case "reset":
		a.clusterCadetReset(st, nodeID, nodes, set, act.Instance)
		// After a rush ticket, the learner's kubeconfig is back on its usual context.
		a.ccExec(ctx, cp, ccRushContextRestore, nil, 20*time.Second)
		res.OK = true
	case "world":
		h := a.clusterCadetWorld(ctx, st, nodeID, cp, set, cl, act.Story, act.Stage)
		res.OK, res.Health = h.OK, h
	case "actor":
		steps, err := a.clusterCadetActor(ctx, cp, set, cl, act.Story, act.Seq)
		if err != nil {
			res.Error = err.Error()
			break
		}
		res.OK, res.Actor = true, steps
	case "audit":
		lines, err := a.clusterCadetAudit(ctx, cp, act.Lab)
		if err != nil {
			res.Error = err.Error()
			break
		}
		res.OK, res.Lines = true, lines
	case "cleanup":
		if story, ok := set.Story(act.Story); ok {
			if script := story.CleanupScript(cl); script != "" {
				run.labMu.Lock()
				_, err := a.ccExec(ctx, cp, script, nil, 4*time.Minute)
				run.labMu.Unlock()
				if err != nil {
					res.Error = err.Error()
					break
				}
			}
		}
		res.OK = true
	default:
		res.Error = "unknown action " + act.Op
	}
	run.put(res)
}

// clusterCadetReset puts back one lab instance: its reset script, then its namespaces.
// The instance is forgotten even when the script fails, so the app is never stuck on it;
// the next health check sweeps any namespace left behind.
func (a *App) clusterCadetReset(st Stack, nodeID string, nodes []clusterCadetNode, set *clustercadet.Set, instanceID string) {
	run := ccRunnerFor(st.ID, nodeID)
	run.mu.Lock()
	key := "reset/" + instanceID
	if run.inflight[key] {
		run.mu.Unlock()
		return
	}
	run.inflight[key] = true
	run.mu.Unlock()
	defer func() { run.mu.Lock(); delete(run.inflight, key); run.mu.Unlock() }()

	inst, found := a.clusterCadetInstance(st.ID, nodeID, instanceID)
	if !found {
		inst = clustercadet.Instance{ID: instanceID}
	}
	var l *clustercadet.LabFile
	if set != nil {
		l, _ = set.Lab(inst.Lab)
	}
	if cp, ok := ccNode(nodes, ""); ok {
		// A reset may restart the API server and rewrite every Secret (the encryption labs), which
		// takes several minutes on a busy cluster: cut short, it leaves the next lab a mess.
		ctx, cancel := context.WithTimeout(context.Background(), ccResetTimeout+time.Minute)
		run.labMu.Lock()
		if _, err := a.ccExec(ctx, cp, clustercadet.ResetScript(l, inst), nil, ccResetTimeout); err != nil {
			log.Printf("stack %d: Cluster Cadet: resetting lab %s: %v", st.ID, instanceID, err)
		}
		run.labMu.Unlock()
		cancel()
	}
	a.clusterCadetUpdateConfig(st.ID, nodeID, func(c *clusterCadetConfig) {
		out := c.Active[:0]
		for _, x := range c.Active {
			if x.ID != instanceID {
				out = append(out, x)
			}
		}
		c.Active = out
	})
	// A lab may have taken part of a story's world with it: put it back.
	if inst.Story != "" && set != nil {
		if cp, ok := ccNode(nodes, ""); ok {
			dep, _ := a.store.GetDeployment(st.ID, nodeID)
			var cfg clusterCadetConfig
			json.Unmarshal(dep.Config, &cfg)
			if stage := cfg.World[inst.Story]; stage != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
				f := frameByID(buildDoc(st), cfg.Frame)
				_, cc, _ := a.clusterCadetResolve(st, buildDoc(st), f)
				a.clusterCadetWorld(ctx, st, nodeID, cp, set, clustercadet.Cluster{ControlPlane: cc.ControlPlane, Workers: cc.Workers}, inst.Story, stage)
				cancel()
			}
		}
	}
}

// clearClusterCadet resets every lab still on the cluster when a Cluster Cadet node is
// removed. Best-effort, and skipped when the cluster is going away too.
func (a *App) clearClusterCadet(ctx context.Context, st Stack, d Deployment) {
	var cfg clusterCadetConfig
	if json.Unmarshal(d.Config, &cfg) != nil || len(cfg.Active) == 0 || cfg.Frame == "" {
		return
	}
	doc := buildDoc(st)
	f := frameByID(doc, cfg.Frame)
	if f.ID == "" {
		return
	}
	nodes, _, err := a.clusterCadetResolve(st, doc, f)
	if err != nil {
		return
	}
	cp, ok := ccNode(nodes, "")
	if !ok {
		return
	}
	set, _ := clusterCadetPacks()
	c, cancel := context.WithTimeout(ctx, ccResetTimeout+2*time.Minute)
	defer cancel()
	for _, inst := range cfg.Active {
		var l *clustercadet.LabFile
		if set != nil {
			l, _ = set.Lab(inst.Lab)
		}
		a.ccExec(c, cp, clustercadet.ResetScript(l, inst), nil, ccResetTimeout)
	}
}

// clusterCadetAddons makes sure the add-ons a lab's skill needs are on the cluster.
func (a *App) clusterCadetAddons(ctx context.Context, cp clusterCadetNode, nodes []clusterCadetNode, set *clustercadet.Set, labID string, run *ccRunner) error {
	addons, err := set.LabAddons(labID)
	if err != nil {
		return err
	}
	for _, ad := range addons {
		if _, err := a.ccExec(ctx, cp, clustercadet.AddonScript(ad.Check), nil, time.Minute); err == nil {
			continue
		}
		run.labMu.Lock()
		// What the install downloads comes from DBCanvas's cache when it can (clustercadet_assets.go).
		a.clusterCadetAddonAssets(ctx, cp, nodes, ad)
		out, err := a.ccExec(ctx, cp, "set -e\n"+clustercadet.AddonScript(ad.Install), nil, 6*time.Minute)
		run.labMu.Unlock()
		if err != nil {
			return fmt.Errorf("installing the add-on %s failed: %v %s", ad.Title, err, ccLastLines(out, 3))
		}
		if _, err := a.ccExec(ctx, cp, clustercadet.AddonScript(ad.Check), nil, time.Minute); err != nil {
			return fmt.Errorf("the add-on %s was installed but its check fails: %v", ad.Title, err)
		}
		a.clusterCadetAddonHarvest(ctx, cp, ad)
	}
	return nil
}

// ccRushContextRE is a context name a rush may ask for (the pack checks the same).
var ccRushContextRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// ccRushContextScript makes a rush ticket's "cluster" in the learner's kubeconfig
// (/root/.kube/config on the control plane): context ctx with a user of its own (the admin's
// credentials under another name) and the ticket's namespace as its default. It then leaves the
// usual context current, so the ticket starts, as on a real exam, with kubectl config
// use-context. Best-effort: a ticket still runs without it.
func ccRushContextScript(ctx, ns string) string {
	return `( K=/root/.kube/config
[ -f "$K" ] || exit 0
export KUBECONFIG=$K
home=$(cat /root/.clustercadet/rush-home 2>/dev/null)
[ -n "$home" ] || home=$(kubectl config current-context 2>/dev/null)
cl=$(kubectl config view -o jsonpath='{.clusters[0].name}')
u=$(kubectl config view -o jsonpath="{.contexts[?(@.name==\"$home\")].context.user}")
d=$(mktemp -d)
kubectl config view --raw -o jsonpath="{.users[?(@.name==\"$u\")].user.client-certificate-data}" | base64 -d > $d/c
kubectl config view --raw -o jsonpath="{.users[?(@.name==\"$u\")].user.client-key-data}" | base64 -d > $d/k
kubectl config set-credentials ` + ctx + `-admin --client-certificate=$d/c --client-key=$d/k --embed-certs=true >/dev/null
rm -rf $d
kubectl config set-context ` + ctx + ` --cluster="$cl" --user=` + ctx + `-admin --namespace=` + shellQuote(ns) + ` >/dev/null
kubectl config use-context "$home" >/dev/null
mkdir -p /root/.clustercadet && echo "$home" > /root/.clustercadet/rush-home ) || true
`
}

// ccRushContextRestore puts the learner's kubeconfig back on its usual context after a rush ticket.
const ccRushContextRestore = `h=$(cat /root/.clustercadet/rush-home 2>/dev/null); [ -n "$h" ] && KUBECONFIG=/root/.kube/config kubectl config use-context "$h" >/dev/null 2>&1; true`
