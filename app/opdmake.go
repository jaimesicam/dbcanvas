package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// opdmake.go: put the operator of a running cluster under the debugger, and take it out again.
//
// It is the recipe of k3ddebug.go without the one part that needs the cluster to be created with it,
// the host port: the page dials the NodePort over the stack's network. It works on a K3D cluster and
// on a Kubeadm one, whose nodes are containers (or VMs) DBCanvas can put files on just the same. On
// Kubeadm nobody but the user installed the operator, so it is found by its image, whatever it is
// called and wherever it runs.
//
// The work is a job of the server, not of the request, and its state is in the cluster's deployment
// record. Every step can be done twice, so a DBCanvas that was stopped halfway starts the same job
// again when it comes back (opdMakeResume).

// opdConfig is what this file keeps in the config of a cluster's nodes (k3dConfig, kubeadmConfig).
type opdConfig struct {
	OpdMade *opdMade    `json:"opdMade,omitempty"`
	OpdJob  *opdMakeJob `json:"opdJob,omitempty"`
}

// opdMade is an operator that was put under the debugger on a running cluster.
type opdMade struct {
	Operator    string `json:"operator"`
	Version     string `json:"version"`
	Namespace   string `json:"namespace"`
	Deployment  string `json:"deployment"`
	SrcDir      string `json:"srcDir"`
	SrcFetched  bool   `json:"srcFetched,omitempty"` // DBCanvas put the source there for this
	BuildDir    string `json:"buildDir"`
	GOARCH      string `json:"goarch"`
	NodePort    int    `json:"nodePort"`
	HostPort    int    `json:"hostPort,omitempty"`
	CR          string `json:"cr,omitempty"`
	CRNamespace string `json:"crNamespace,omitempty"`
	At          int64  `json:"at"` // unix ms
	By          string `json:"by,omitempty"`
}

// opdMakeJob is one run of make or unmake.
type opdMakeJob struct {
	Action     string   `json:"action"` // make | unmake
	Status     string   `json:"status"` // running | done | failed
	Phase      string   `json:"phase"`
	Percent    int      `json:"percent"`
	Log        []string `json:"log"`
	Error      string   `json:"error,omitempty"`
	Deployment string   `json:"deployment,omitempty"` // ns/name, when one was chosen
	By         string   `json:"by,omitempty"`
	StartedAt  int64    `json:"startedAt"` // unix ms
	EndedAt    int64    `json:"endedAt,omitempty"`
	Tries      int      `json:"tries,omitempty"` // how often a restart of DBCanvas interrupted it

	mu   *sync.Mutex
	save func(opdMakeJob)
}

const (
	opdMakeTimeout  = time.Hour
	opdMakeMaxTries = 3
)

// opdMakeSays is what the person is told before it happens.
var opdMakeSays = []string{
	"The operator's pod restarts. Until it is back, usually within a minute, nothing in the cluster is reconciled. The database pods are not touched.",
	"It runs the same release, built again without optimisations and started under the Delve debugger. It is slower than the release build.",
	"Its health probes and its leader election are turned off, because a paused operator would fail both and be restarted. Do not run a second copy of it.",
	"The first build of a release takes a few minutes. It is kept, so the next one is quick.",
	"Back to the release build undoes all of it.",
}

var opdUnmakeSays = []string{
	"The operator's pod restarts with its release build, its health probes and its leader election, as they were before.",
	"The debugger's Service, its programs and the source it kept are removed from the cluster. Markers stop working; kept passes stay.",
}

func (j *opdMakeJob) snapshot() opdMakeJob {
	if j.mu != nil {
		j.mu.Lock()
		defer j.mu.Unlock()
	}
	c := *j
	c.Log = append([]string{}, j.Log...)
	c.mu, c.save = nil, nil
	return c
}

func (j *opdMakeJob) change(f func()) {
	j.mu.Lock()
	f()
	j.mu.Unlock()
	if j.save != nil {
		j.save(j.snapshot())
	}
}

func (j *opdMakeJob) phase(what string, percent int) {
	j.change(func() { j.Phase, j.Percent = what, percent })
}

func (j *opdMakeJob) logln(line string) {
	j.change(func() {
		if j.Log = append(j.Log, line); len(j.Log) > 100 {
			j.Log = j.Log[len(j.Log)-100:]
		}
	})
}

// opdMaking holds the running jobs by source.
var opdMaking = struct {
	sync.Mutex
	m map[string]*opdMakeJob
}{m: map[string]*opdMakeJob{}}

func opdMakeRunning(src string) *opdMakeJob {
	opdMaking.Lock()
	defer opdMaking.Unlock()
	return opdMaking.m[src]
}

// ---------------------------------------------------------------- the cluster

// opdPlace is a cluster as this file works on it.
type opdPlace struct {
	Src     string
	Stack   Stack
	Doc     designDoc
	Frame   designFrame
	Server  Deployment
	Kubeadm bool
	Cfg     k3dConfig // K3D: as recorded. Kubeadm: only opdConfig and the cluster's name
}

func (a *App) opdPlaceOf(src *k8sSource) (*opdPlace, error) {
	if src.Kind != "live" {
		return nil, errors.New("Only a cluster in one of your stacks can be changed: DBCanvas has to put files on its nodes. The operator's passes can still be watched.")
	}
	st, err := a.store.GetStack(src.StackID)
	if err != nil {
		return nil, errors.New("that stack is not here any more")
	}
	p := &opdPlace{Src: src.ID, Stack: st}
	if json.Unmarshal(st.Design, &p.Doc) != nil {
		return nil, errors.New("invalid stack design")
	}
	if p.Frame, p.Server, err = a.k8sFrameAndServer(st, p.Doc, src.FrameID); err != nil {
		return nil, err
	}
	p.Kubeadm = p.Frame.Type == "kubeadm"
	if p.Kubeadm {
		var c kubeadmConfig
		json.Unmarshal(p.Server.Config, &c)
		p.Cfg = k3dConfig{Cluster: c.Cluster, opdConfig: c.opdConfig}
	} else {
		json.Unmarshal(p.Server.Config, &p.Cfg)
	}
	return p, nil
}

func (a *App) opdPlaceCtx(ctx context.Context, p *opdPlace) context.Context {
	return withEngine(ctx, a.depEngine(p.Stack, p.Server.NodeID))
}

// opdMembers are the node ids of the frame that are deployed, the server among them.
func (a *App) opdMembers(p *opdPlace) []Deployment {
	var out []Deployment
	for _, n := range p.Doc.Nodes {
		if n.FrameID != p.Frame.ID || n.Type != p.Frame.Type {
			continue
		}
		if d, err := a.store.GetDeployment(p.Stack.ID, n.ID); err == nil && d.ContainerID != "" {
			out = append(out, d)
		}
	}
	return out
}

func (a *App) opdK3DNodes(ctx context.Context, cfg *k3dConfig) ([]opdMakeNode, error) {
	var out []opdMakeNode
	for i := 0; i < cfg.Nodes; i++ {
		name := k3dNodeContainer(cfg.Cluster, i)
		cid, ok, err := a.engCtx(ctx).ContainerByName(ctx, name)
		if err != nil || !ok {
			return nil, fmt.Errorf("node container %s not found", name)
		}
		out = append(out, opdMakeNode{Name: name, ID: cid})
	}
	return out, nil
}

func (a *App) opdNodes(ctx context.Context, p *opdPlace) ([]opdMakeNode, error) {
	if !p.Kubeadm {
		return a.opdK3DNodes(ctx, &p.Cfg)
	}
	var out []opdMakeNode
	for _, d := range a.opdMembers(p) {
		if d.State != DeployRunning {
			return nil, fmt.Errorf("node %s is not running: the operator could be started there without its debug build", nodeLabel(p.Doc, d.NodeID))
		}
		out = append(out, opdMakeNode{Name: nodeLabel(p.Doc, d.NodeID), ID: d.ContainerID})
	}
	return out, nil
}

// opdEditMu keeps two writers of one record from losing each other's change.
var opdEditMu sync.Mutex

// opdEditConfig changes keys of deployed nodes' config and leaves the rest as it is; nil removes one.
func (a *App) opdEditConfig(stackID int64, nodeIDs []string, set map[string]any) error {
	opdEditMu.Lock()
	defer opdEditMu.Unlock()
	for _, id := range nodeIDs {
		d, err := a.store.GetDeployment(stackID, id)
		if err != nil {
			return err
		}
		raw, err := opdSetKeys(d.Config, set)
		if err != nil {
			return err
		}
		if err := a.store.SetDeploymentConfig(stackID, id, raw); err != nil {
			return err
		}
	}
	return nil
}

func opdSetKeys(config json.RawMessage, set map[string]any) (json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	if len(config) > 0 {
		if err := json.Unmarshal(config, &m); err != nil {
			return nil, err
		}
	}
	for k, v := range set {
		if v == nil {
			delete(m, k)
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		m[k] = b
	}
	return json.Marshal(m)
}

// ---------------------------------------------------------------- what can be done

// opdMakeInfo is what the page shows about making an operator debuggable: GET /api/opdebug/make.
type opdMakeInfo struct {
	Src         string `json:"src"`
	Label       string `json:"label"`
	Kind        string `json:"kind"`  // k3d | kubeadm | kubeconfig
	State       string `json:"state"` // release | debug | none
	Operator    string `json:"operator,omitempty"`
	OperatorVer string `json:"operatorVer,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Deployment  string `json:"deployment,omitempty"` // ns/name
	Can         bool   `json:"can"`                  // make can be started
	CanUndo     bool   `json:"canUndo"`              // unmake can be started
	Why         string `json:"why,omitempty"`        // why neither
	Making      bool   `json:"making"`               // a job runs
	// The job that runs, or the last one; Status is "" when there was none.
	Status    string              `json:"status"`         // running | done | failed
	Undo      bool                `json:"undo,omitempty"` // it goes, or went, back to the release build
	Phase     string              `json:"phase,omitempty"`
	Pct       int                 `json:"pct"`
	Steps     []opdMakeStep       `json:"steps,omitempty"`
	Log       []string            `json:"log,omitempty"`
	Error     string              `json:"error,omitempty"`
	By        string              `json:"by,omitempty"`
	StartedAt int64               `json:"startedAt,omitempty"`
	EndedAt   int64               `json:"endedAt,omitempty"`
	HostPort  int                 `json:"hostPort,omitempty"`
	Says      []string            `json:"says"`     // what make does, to read before
	UndoSays  []string            `json:"undoSays"` // the same for unmake
	Choices   []opdOperatorDeploy `json:"choices,omitempty"`
}

type opdMakeStep struct {
	Label string `json:"label"`
	State string `json:"state"` // done | running | failed | waiting
}

// The phases of both jobs, with the percent each begins at.
var opdMakePhases = map[string][]struct {
	Pct   int
	Label string
}{
	"make": {{3, "Look at the operator"}, {8, "Read its source"}, {15, "Build it with debug information"}, {65, "Copy it to the nodes"},
		{78, "Restart it under the debugger"}, {92, "Wait for the debugger to answer"}},
	"unmake": {{5, "End the debug session"}, {20, "Restart it from its release build"}, {70, "Remove the debugger's files"}, {95, "Finish"}},
}

// opdMakeSteps is a job as a list to follow.
func opdMakeSteps(j opdMakeJob) []opdMakeStep {
	ph := opdMakePhases[j.Action]
	out := make([]opdMakeStep, len(ph))
	for i, p := range ph {
		out[i] = opdMakeStep{Label: p.Label, State: "waiting"}
		switch {
		case j.Status == "done" || (i+1 < len(ph) && j.Percent >= ph[i+1].Pct):
			out[i].State = "done"
		case j.Percent >= p.Pct:
			out[i].State = j.Status
		}
	}
	return out
}

func (in *opdMakeInfo) job(j *opdMakeJob) {
	if j == nil {
		return
	}
	s := j.snapshot()
	in.Status, in.Undo, in.Phase, in.Pct, in.Log, in.Error = s.Status, s.Action == "unmake", s.Phase, s.Percent, s.Log, s.Error
	in.By, in.StartedAt, in.EndedAt, in.Steps = s.By, s.StartedAt, s.EndedAt, opdMakeSteps(s)
}

// opdCanMake says, from the record and with no question to the cluster, whether Make debuggable
// would work on a source and whether it is running now. why is set when it cannot be done, and
// emptied when it can. A cluster whose operator DBCanvas did not install is answered with yes: GET
// make looks at it.
func (a *App) opdCanMake(src *k8sSource, why *string) (can, making bool) {
	if why == nil {
		why = new(string)
	}
	p, err := a.opdPlaceOf(src)
	if err != nil {
		*why = err.Error()
		return false, false
	}
	making = opdMakeRunning(src.ID) != nil || (p.Cfg.OpdJob != nil && p.Cfg.OpdJob.Status == "running")
	*why = ""
	if op := p.Cfg.Operator; op != "" {
		*why = opdOperatorRefusal(op)
	}
	if *why == "" && a.opdStillDeploying(p.Stack.ID) {
		*why = opdDeployingWhy
	}
	if _, err := a.k3dDebugResolveTarget(p.Stack, p.Doc, p.Frame.ID); err == nil {
		return false, making
	}
	return *why == "" && !making, making
}

// opdSeen remembers for a minute which operator a cluster runs: a list of clusters asks often.
var opdSeen sync.Map // source → opdSeenOp

type opdSeenOp struct {
	at time.Time
	op opdOperatorDeploy
}

// opdOperatorOf is the operator of a cluster DBCanvas did not install one on (Kubeadm, or K3D with
// none): the one under the debugger, else what the cluster itself says. Op is "" for none.
func (a *App) opdOperatorOf(ctx context.Context, src *k8sSource) opdOperatorDeploy {
	p, err := a.opdPlaceOf(src)
	if err != nil {
		return opdOperatorDeploy{}
	}
	if m := p.Cfg.OpdMade; m != nil {
		return opdOperatorDeploy{Op: m.Operator, Version: m.Version, Namespace: m.Namespace, Name: m.Deployment, Patched: true}
	}
	if p.Cfg.Operator != "" { // DBCanvas installed it: the record says so, with no question to the cluster
		return opdOperatorDeploy{}
	}
	if v, ok := opdSeen.Load(src.ID); ok && time.Since(v.(opdSeenOp).at) < time.Minute {
		return v.(opdSeenOp).op
	}
	ctx, cancel := context.WithTimeout(a.opdPlaceCtx(ctx, p), 3*time.Second)
	defer cancel()
	var o opdOperatorDeploy
	if ops, err := a.opdFindOperators(ctx, p.Server.ContainerID); err == nil && len(ops) > 0 {
		o = ops[0]
	}
	opdSeen.Store(src.ID, opdSeenOp{time.Now(), o})
	return o
}

const opdDeployingWhy = "The stack is still being deployed. Wait until it is up."

func (a *App) opdStillDeploying(stackID int64) bool {
	_, running := a.deploys.Load(stackID)
	return running || a.deployInProgress(stackID)
}

func (a *App) opdMakeInfoOf(ctx context.Context, src *k8sSource) opdMakeInfo {
	in := opdMakeInfo{Src: src.ID, Label: src.Label, Kind: "kubeconfig", State: "none", Says: opdMakeSays, UndoSays: opdUnmakeSays}
	p, err := a.opdPlaceOf(src)
	if err != nil {
		in.Why = err.Error()
		return in
	}
	in.Kind = p.Frame.Type
	in.job(p.Cfg.OpdJob)
	if j := opdMakeRunning(src.ID); j != nil {
		in.job(j)
	}
	// Running in the record alone: between a restart and opdMakeResume.
	in.Making = in.Status == "running"
	if t, err := a.k3dDebugResolveTarget(p.Stack, p.Doc, p.Frame.ID); err == nil {
		in.State, in.Operator, in.OperatorVer, in.Namespace, in.HostPort = "debug", t.Operator, t.OperatorVer, t.Namespace, t.HostPort
		in.Deployment, in.CanUndo = t.Namespace+"/"+t.Deployment, !in.Making
		return in
	}
	op := p.Cfg.Operator
	if op != "" {
		in.State, in.Operator, in.OperatorVer, in.Namespace = "release", op, p.Cfg.OperatorVer, p.Cfg.Namespace
		in.Why = opdOperatorRefusal(op)
		if repo := k3dOperatorRepos[op]; repo != "" {
			in.Deployment = p.Cfg.Namespace + "/" + repo
		}
	} else {
		cctx, cancel := context.WithTimeout(a.opdPlaceCtx(ctx, p), 15*time.Second)
		defer cancel()
		ops, err := a.opdFindOperators(cctx, p.Server.ContainerID)
		switch {
		case err != nil:
			in.Why = "The cluster did not answer: " + err.Error()
		case len(ops) == 0:
			in.Why = opdOperatorRefusal("")
		default:
			o := ops[0]
			in.State, in.Operator, in.OperatorVer, in.Namespace, in.Deployment = "release", o.Op, o.Version, o.Namespace, o.ref()
			in.Why = opdRefusal(o)
			if len(ops) > 1 {
				in.Choices = ops
			}
		}
	}
	if in.Why == "" && a.opdStillDeploying(p.Stack.ID) {
		in.Why = opdDeployingWhy
	}
	in.Can = in.Why == "" && !in.Making
	return in
}

func (a *App) opdFindOperators(ctx context.Context, serverID string) ([]opdOperatorDeploy, error) {
	out, err := a.kubectl(ctx, serverID, "get", "deployments", "-A", "-o", "json")
	if err != nil {
		return nil, err
	}
	return opdOperatorsIn([]byte(out))
}

func (a *App) opdReadDeployment(ctx context.Context, serverID, ns, name string) (opdOperatorDeploy, error) {
	out, err := a.kubectl(ctx, serverID, "-n", ns, "get", "deployment", name, "-o", "json")
	if err != nil {
		return opdOperatorDeploy{}, err
	}
	o, ok := opdReadOperator([]byte(out))
	if !ok {
		return o, fmt.Errorf("deployment %s/%s runs no operator DBCanvas knows", ns, name)
	}
	return o, nil
}

// opdPick chooses the operator to work on: the one named, the one DBCanvas installed, or the only
// one there is.
func opdPick(ops []opdOperatorDeploy, want, installedOp, installedNS string) (opdOperatorDeploy, error) {
	if len(ops) == 0 {
		return opdOperatorDeploy{}, errors.New(opdOperatorRefusal(""))
	}
	for _, o := range ops {
		if o.ref() == want {
			return o, nil
		}
	}
	if want != "" {
		return opdOperatorDeploy{}, fmt.Errorf("there is no operator %s on this cluster", want)
	}
	for _, o := range ops {
		if installedOp != "" && o.Op == installedOp && o.Namespace == installedNS {
			return o, nil
		}
	}
	return ops[0], nil
}

// ---------------------------------------------------------------- the job

// opdMakeStart runs make or unmake in the background. It returns the job that is running, which may
// be one somebody else started.
func (a *App) opdMakeStart(p *opdPlace, action, deployment, by string, tries int) (*opdMakeJob, error) {
	opdMaking.Lock()
	defer opdMaking.Unlock()
	if j := opdMaking.m[p.Src]; j != nil {
		if j.Action == action {
			return j, nil
		}
		return nil, errors.New("the operator is being changed right now. Wait until that is done")
	}
	j := &opdMakeJob{Action: action, Status: "running", Phase: "Starting", Log: []string{}, Deployment: deployment, By: by,
		StartedAt: time.Now().UnixMilli(), Tries: tries, mu: &sync.Mutex{}}
	j.save = func(s opdMakeJob) {
		if err := a.opdEditConfig(p.Stack.ID, []string{p.Server.NodeID}, map[string]any{"opdJob": s}); err != nil {
			log.Printf("stack %d: the state of making its operator debuggable was not saved: %v", p.Stack.ID, err)
		}
	}
	opdMaking.m[p.Src] = j
	go func() {
		ctx, cancel := context.WithTimeout(a.opdPlaceCtx(context.Background(), p), opdMakeTimeout)
		defer cancel()
		run := a.opdMakeRun
		if action == "unmake" {
			run = a.opdUnmakeRun
		}
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("it stopped on a fault in DBCanvas: %v", r)
				}
			}()
			return run(ctx, p, j)
		}()
		j.change(func() {
			j.EndedAt = time.Now().UnixMilli()
			if err != nil {
				j.Status, j.Error = "failed", err.Error()
				return
			}
			j.Status, j.Phase, j.Percent = "done", "Done", 100
		})
		a.opdRetarget(ctx, p.Src)
		opdMaking.Lock()
		delete(opdMaking.m, p.Src)
		opdMaking.Unlock()
		title, sev := "Operator restarted under the debugger", "warning"
		if action == "unmake" {
			title, sev = "Operator back on its release build", "info"
		}
		detail := p.Frame.Label
		if err != nil {
			title, sev = "Operator not changed: "+map[string]string{"make": "making it debuggable", "unmake": "going back to the release build"}[action]+" failed", "error"
			detail += ": " + err.Error()
		}
		a.recordStackEvent(p.Stack.ID, p.Server.NodeID, "action", sev, title, detail, by)
	}()
	return j, nil
}

// opdLogOnly keeps a part shared with a deploy from moving this job's bar to a deploy's percent.
type opdLogOnly struct{ opdProg }

func (opdLogOnly) phase(string, int) {}

// opdMakeTar is the operator's source as a tar: from the server node, where a deploy left it, or
// downloaded and put there. fetched says it was put there now.
func (a *App) opdMakeTar(ctx context.Context, p *opdPlace, cfg *k3dConfig, pr opdProg) (tarball []byte, fetched bool, err error) {
	repo := k3dOperatorRepos[cfg.Operator]
	eng := a.engCtx(ctx)
	if rc, err := eng.GetArchiveStream(ctx, p.Server.ContainerID, cfg.OperatorSrc); err == nil {
		b, rerr := io.ReadAll(io.LimitReader(rc, 512<<20))
		rc.Close()
		if rerr == nil {
			if _, err := k3dDebugGoVersion(b, fmt.Sprintf("%s-%s", repo, cfg.OperatorVer)); err == nil {
				pr.logln("operator source: the release's, on the first node (" + cfg.OperatorSrc + ")")
				return b, false, nil
			}
		}
	}
	b, err := a.k3dFetchOperator(ctx, p.Server.ContainerID, repo, cfg, opdLogOnly{pr})
	if err != nil {
		return nil, false, fmt.Errorf("the source of release %s could not be had: %w", cfg.OperatorVer, err)
	}
	return b, true, nil
}

func (a *App) opdMakeRun(ctx context.Context, p *opdPlace, j *opdMakeJob) error {
	server := p.Server.ContainerID
	j.phase("Looking at the operator", 3)
	ops, err := a.opdFindOperators(ctx, server)
	if err != nil {
		return err
	}
	op, err := opdPick(ops, j.Deployment, p.Cfg.Operator, p.Cfg.Namespace)
	if err != nil {
		return err
	}
	if op.Version == "" && op.Op == p.Cfg.Operator {
		op.Version = p.Cfg.OperatorVer
	}
	if why := opdRefusal(op); why != "" {
		return errors.New(why)
	}
	if ns, err := a.kubectl(ctx, server, "get", "namespace", op.Namespace, "-o",
		`jsonpath={.metadata.labels.pod-security\.kubernetes\.io/enforce}`); err == nil && (ns == "baseline" || ns == "restricted") {
		return fmt.Errorf("namespace %s enforces the %q Pod Security standard, which forbids what a debugger needs (a folder of the node, and the right to trace a process)", op.Namespace, ns)
	}
	if op.Replicas > 1 {
		j.logln(fmt.Sprintf("the operator runs %d copies; one runs under the debugger, and the others are stopped until the release build is back", op.Replicas))
	}
	// Tied to the release that runs, which may not be the one the cluster was deployed with.
	cfg := p.Cfg
	cfg.Operator, cfg.OperatorVer, cfg.Namespace = op.Op, op.Version, op.Namespace
	cfg.OperatorSrc = fmt.Sprintf("%s/%s-%s", k3dOperatorDir, k3dOperatorRepos[op.Op], op.Version)
	cfg.repoStack, cfg.repoNode = p.Stack.ID, p.Frame.RepositoryNodeID
	made := opdMade{Operator: op.Op, Version: op.Version, Namespace: op.Namespace, Deployment: op.Name, SrcDir: cfg.OperatorSrc,
		BuildDir: k3dDebugBuildDir(op.Op), GOARCH: k3dDebugGOARCH(), NodePort: k3dDebugNodePort, At: time.Now().UnixMilli(), By: j.By}
	if was := p.Cfg.OpdMade; was != nil && was.SrcDir == made.SrcDir {
		made.SrcFetched = was.SrcFetched
	}
	made.CR, made.CRNamespace = a.opdFindCR(ctx, server, op.Op, op.Namespace, k3dCRName(p.Frame))

	// Already under the debugger, from a deploy or from the run a restart cut short: then only what
	// is missing is added, and the operator is not restarted again.
	up := op.Patched && a.opdDelveAnswers(ctx, p, &made, 5*time.Second) == nil
	if up {
		j.logln("the operator runs under the debugger already: it is not restarted")
		if res, err := a.engCtx(ctx).Exec(ctx, server, []string{"test", "-d", opdDepDir + "/std"}, nil); err == nil && res.Code == 0 {
			return a.opdMakeRecord(ctx, p, &made)
		}
	}

	j.phase("Reading the operator's source", 8)
	tarball, fetched, err := a.opdMakeTar(ctx, p, &cfg, j)
	if err != nil {
		return err
	}
	made.SrcFetched = made.SrcFetched || (fetched && p.Kubeadm)
	j.phase("Building the operator with debug information", 15)
	a.opdRemoveBuildersOnRetry(ctx, p.Stack.ID, j.Tries)
	b, release, err := a.opdBuildFor(ctx, p.Stack, tarball, &cfg, j)
	if err != nil {
		return err
	}
	defer release()

	j.phase("Copying it to the nodes", 65)
	if !up {
		nodes, err := a.opdNodes(ctx, p)
		if err != nil {
			return err
		}
		if err := a.opdDropBinaries(ctx, b, nodes, j); err != nil {
			return err
		}
	}
	a.opdDropSources(ctx, b, server, j)

	if !up {
		j.phase("Restarting the operator under the debugger", 78)
		if err := a.k3dDebugPatch(ctx, server, op, k3dDebugOpArgs(tarball, &cfg, j), j); err != nil {
			return err
		}
		j.phase("Waiting for the debugger to answer", 92)
		if err := a.opdDelveAnswers(ctx, p, &made, 90*time.Second); err != nil {
			j.logln("the debugger does not answer: putting the operator back to its release build")
			if uerr := a.opdPutBack(ctx, p, op, j); uerr != nil {
				j.logln(uerr.Error())
			}
			return fmt.Errorf("the operator restarted, but the debugger in it does not answer: %w", err)
		}
		j.logln("the debugger answers, and the operator is running")
	}
	return a.opdMakeRecord(ctx, p, &made)
}

func (a *App) opdRemoveBuildersOnRetry(ctx context.Context, stackID int64, tries int) {
	if tries > 0 {
		a.opdRemoveBuilders(ctx, stackID)
	}
}

// opdMakeRecord writes the debugger into the cluster's record, which is what k3dDebugResolveTarget
// reads. K3D also gets the fields a debug deploy writes: its panel shows them.
func (a *App) opdMakeRecord(ctx context.Context, p *opdPlace, made *opdMade) error {
	set := map[string]any{"opdMade": made}
	if p.Kubeadm {
		return a.opdEditConfig(p.Stack.ID, []string{p.Server.NodeID}, set)
	}
	// The host port is there when the cluster was created with it, and only then.
	if ports, err := a.engCtx(ctx).ContainerPorts(ctx, p.Server.ContainerID); err == nil {
		made.HostPort = ports[made.NodePort]
	}
	set["debugStatus"], set["debugNodePort"], set["debugPort"] = "listening", made.NodePort, made.HostPort
	set["debugBuildDir"], set["debugGoarch"] = made.BuildDir, made.GOARCH
	return a.opdEditConfig(p.Stack.ID, a.opdMemberIDs(p), set)
}

func (a *App) opdMemberIDs(p *opdPlace) []string {
	var ids []string
	for _, d := range a.opdMembers(p) {
		ids = append(ids, d.NodeID)
	}
	return ids
}

// opdDelveAnswers waits until Delve says that the operator runs.
func (a *App) opdDelveAnswers(ctx context.Context, p *opdPlace, m *opdMade, wait time.Duration) error {
	t := k3dDebugTarget{ServerID: p.Server.ContainerID, NodePort: m.NodePort}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var last error
	for {
		last = func() error {
			addr, err := a.k3dDebugDialAddr(ctx, t)
			if err != nil {
				return err
			}
			c, err := dlvDial(ctx, a.stackDial(p.Stack.ID, p.Server.ContainerID), addr)
			if err != nil {
				return err
			}
			defer c.Close()
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			st, err := c.state(cctx)
			if err == nil && st.Exited {
				err = errors.New("the operator exited")
			}
			return err
		}()
		if last == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(time.Second):
		}
	}
}

// opdFindCR is the custom resource a reconcile is forced on: the one of that name, or the first.
// Both empty when there is none yet.
func (a *App) opdFindCR(ctx context.Context, serverID, op, ns, want string) (name, namespace string) {
	out, err := a.kubectl(ctx, serverID, "get", k3dDebugCRKind[op], "-A", "-o",
		`jsonpath={range .items[*]}{.metadata.namespace}/{.metadata.name}{"\n"}{end}`)
	if err != nil {
		return "", ""
	}
	return opdPickCR(strings.Fields(out), ns, want)
}

func opdPickCR(refs []string, ns, want string) (name, namespace string) {
	best := -1
	for _, r := range refs {
		n, c, ok := strings.Cut(r, "/")
		if !ok {
			continue
		}
		score := 0
		if n == ns {
			score++
		}
		if c == want {
			score += 2
		}
		if score > best {
			best, name, namespace = score, c, n
		}
	}
	return name, namespace
}

// ---------------------------------------------------------------- back to the release build

// opdRestoreRelease puts a Deployment's release spec back and waits for it. A Deployment that has no
// debugger in it is left alone.
func (a *App) opdRestoreRelease(ctx context.Context, serverID, ns, name string, pr opdProg) error {
	op, err := a.opdReadDeployment(ctx, serverID, ns, name)
	if err != nil {
		return err
	}
	var sets string
	if op.Patched && op.Release == nil {
		if sets, err = a.kubectl(ctx, serverID, "-n", ns, "get", "replicasets", "-o", "json"); err != nil {
			return err
		}
	}
	patch := func(p string) error {
		_, err := a.kubectl(ctx, serverID, "-n", ns, "patch", "deployment/"+name, "--type=json", "-p", p)
		return err
	}
	var second string
	switch {
	case op.Patched:
		rel, err := opdRelease(op, []byte(sets))
		if err != nil {
			return err
		}
		var first string
		first, second = opdRestorePatches(rel, op.Release != nil)
		if err := patch(first); err != nil {
			return fmt.Errorf("put the operator's release settings back: %w", err)
		}
	case op.Release != nil: // the run before this one got as far as the template
		_, second = opdRestorePatches(*op.Release, true)
	default:
		pr.logln("the operator runs its release build already")
		return nil
	}
	if _, err := a.kubectl(ctx, serverID, "-n", ns, "rollout", "status", "deployment/"+name, "--timeout=300s"); err != nil {
		return fmt.Errorf("the release build did not come up: %w", err)
	}
	if second != "" {
		if err := patch(second); err != nil {
			return fmt.Errorf("put the operator's update strategy back: %w", err)
		}
	}
	pr.logln("the operator runs its release build again, with the settings it had")
	return nil
}

// opdPutBack undoes everything on the cluster: the Service, the pod spec, the files.
func (a *App) opdPutBack(ctx context.Context, p *opdPlace, op opdOperatorDeploy, pr opdProg) error {
	server := p.Server.ContainerID
	if _, err := a.kubectl(ctx, server, "-n", op.Namespace, "delete", "service", op.Name+"-delve", "--ignore-not-found"); err != nil {
		return fmt.Errorf("remove the debugger's Service: %w", err)
	}
	if err := a.opdRestoreRelease(ctx, server, op.Namespace, op.Name, pr); err != nil {
		return err
	}
	if j, ok := pr.(*opdMakeJob); ok && j.Action == "unmake" {
		j.phase("Removing the debugger's files", 70)
	}
	nodes, err := a.opdNodes(ctx, p)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		dirs := []string{"rm", "-rf", k3dDebugNodeDir}
		if m := p.Cfg.OpdMade; m != nil && m.SrcFetched && n.ID == server && strings.HasPrefix(m.SrcDir, k3dOperatorDir+"/") {
			dirs = append(dirs, m.SrcDir)
		}
		if res, err := a.engCtx(ctx).Exec(ctx, n.ID, dirs, nil); err != nil || res.Code != 0 {
			pr.logln("the debugger's files are still in " + k3dDebugNodeDir + " on " + n.Name)
		}
	}
	pr.logln("the debugger's Service and files are removed")
	return nil
}

// opdEndSession lets go of the operator before its pod goes away. The session object stays: it holds
// the markers, and its viewers go on watching.
func (a *App) opdEndSession(p *opdPlace, by string) {
	const why = "the operator goes back to its release build"
	for _, key := range []string{p.Src, k3dDebugTarget{StackID: p.Stack.ID, FrameID: p.Frame.ID}.key()} {
		v, _ := a.debugSessions.Load(key)
		switch s := v.(type) {
		case interface{ detach(why, by string) }:
			s.detach(why, by)
		case interface{ teardown(string) }:
			s.teardown(why)
		}
	}
}

func (a *App) opdUnmakeRun(ctx context.Context, p *opdPlace, j *opdMakeJob) error {
	server := p.Server.ContainerID
	j.phase("Ending the debug session", 5)
	a.opdEndSession(p, j.By)
	ns, name := p.Cfg.Namespace, k3dOperatorRepos[p.Cfg.Operator]
	if m := p.Cfg.OpdMade; m != nil {
		ns, name = m.Namespace, m.Deployment
	}
	if name == "" {
		return errors.New("no operator of this cluster is under the debugger")
	}
	j.phase("Restarting the operator from its release build", 20)
	op, err := a.opdReadDeployment(ctx, server, ns, name)
	if err != nil {
		return err
	}
	if err := a.opdPutBack(ctx, p, op, j); err != nil {
		return err
	}
	opdSeen.Delete(p.Src)
	j.phase("Finishing", 95)
	if p.Kubeadm {
		return a.opdEditConfig(p.Stack.ID, []string{p.Server.NodeID}, map[string]any{"opdMade": nil})
	}
	return a.opdEditConfig(p.Stack.ID, a.opdMemberIDs(p), map[string]any{"opdMade": nil,
		"debugStatus": "", "debugNodePort": 0, "debugPort": 0, "debugBuildDir": "", "debugGoarch": ""})
}

// ---------------------------------------------------------------- after a restart

// opdMakeResume starts again the jobs that a stopped DBCanvas left running. Called once at startup.
func (a *App) opdMakeResume(ctx context.Context) {
	stacks, err := a.store.ListStacks()
	if err != nil {
		return
	}
	for _, s := range stacks {
		deps, _ := a.store.ListDeployments(s.ID)
		for _, d := range deps {
			var c opdConfig
			if !strings.Contains(string(d.Config), `"opdJob"`) || json.Unmarshal(d.Config, &c) != nil || c.OpdJob == nil || c.OpdJob.Status != "running" {
				continue
			}
			st, err := a.store.GetStack(s.ID)
			if err != nil {
				continue
			}
			frame := ""
			for _, n := range buildDoc(st).Nodes {
				if n.ID == d.NodeID {
					frame = n.FrameID
				}
			}
			go a.opdMakeAgain(ctx, d, fmt.Sprintf("live:%d/%s", s.ID, frame), *c.OpdJob)
		}
	}
}

func (a *App) opdMakeAgain(ctx context.Context, d Deployment, src string, was opdMakeJob) {
	giveUp := func(why string) {
		was.Status, was.Error, was.EndedAt = "failed", why, time.Now().UnixMilli()
		a.opdEditConfig(d.StackID, []string{d.NodeID}, map[string]any{"opdJob": was})
	}
	if was.Tries+1 >= opdMakeMaxTries {
		giveUp("DBCanvas was restarted while this ran, more than once. Start it again: it carries on from what is there")
		return
	}
	// Docker and the cluster may be starting up themselves.
	var last error
	for until := time.Now().Add(5 * time.Minute); time.Now().Before(until); {
		s, _, err := a.k8sSourceOf(ctx, src)
		if err == nil {
			var p *opdPlace
			if p, err = a.opdPlaceOf(s); err == nil {
				if _, err = a.kubectl(a.opdPlaceCtx(ctx, p), p.Server.ContainerID, "get", "--raw", "/readyz"); err == nil {
					j, err := a.opdMakeStart(p, was.Action, was.Deployment, was.By, was.Tries+1)
					if err == nil {
						j.logln("DBCanvas was restarted while this ran: it was started again")
						log.Printf("stack %d: carrying on with the operator's %s", d.StackID, was.Action)
					}
					return
				}
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	giveUp("DBCanvas was restarted while this ran, and the cluster did not answer afterwards: " + last.Error())
}

// ---------------------------------------------------------------- HTTP

// opdMakeSource resolves ?src=, or "src" in the body, and reads the rest of the body.
func (a *App) opdMakeSource(w http.ResponseWriter, r *http.Request) (*k8sSource, string, bool) {
	var body struct {
		Src        string `json:"src"`
		Deployment string `json:"deployment"`
	}
	if r.Method != http.MethodGet && r.ContentLength != 0 {
		if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid request body")
			return nil, "", false
		}
	}
	if q := r.URL.Query(); q.Get("src") == "" && body.Src != "" {
		q.Set("src", body.Src)
		r.URL.RawQuery = q.Encode()
	}
	s, ok := a.k8sSource(w, r)
	return s, strings.TrimSpace(body.Deployment), ok
}

// handleOpdMake: GET says what can be done and how far a job is, POST starts making the operator
// debuggable. Both answer with opdMakeInfo.
func (a *App) handleOpdMake(w http.ResponseWriter, r *http.Request) {
	src, dep, ok := a.opdMakeSource(w, r)
	if !ok {
		return
	}
	in := a.opdMakeInfoOf(r.Context(), src)
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, in)
		return
	}
	// A choice among several operators is judged by the job; a debuggable one gets what it lacks.
	if in.Why != "" && (dep == "" || in.Choices == nil) {
		writeErr(w, http.StatusConflict, in.Why)
		return
	}
	a.opdMakeGo(w, r, src, "make", dep)
}

func (a *App) handleOpdUnmake(w http.ResponseWriter, r *http.Request) {
	src, _, ok := a.opdMakeSource(w, r)
	if !ok {
		return
	}
	if in := a.opdMakeInfoOf(r.Context(), src); in.State != "debug" && !in.Making {
		writeErr(w, http.StatusConflict, firstNonEmpty(in.Why, "The operator runs its release build already."))
		return
	}
	a.opdMakeGo(w, r, src, "unmake", "")
}

func (a *App) opdMakeGo(w http.ResponseWriter, r *http.Request, src *k8sSource, action, deployment string) {
	u, _ := a.currentUser(r)
	p, err := a.opdPlaceOf(src)
	if err == nil {
		_, err = a.opdMakeStart(p, action, deployment, u.Username, 0)
	}
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, a.opdMakeInfoOf(r.Context(), src))
}
