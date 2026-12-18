package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dbcanvas/internal/clustercadet"
)

// Cluster Cadet (Type=="clustercadet"): a Kubernetes learning app linked to one Kubeadm
// Cluster on the canvas. The learner reads concept cards, memorizes commands by typing them,
// and passes labs on the real cluster before the next skill unlocks. The app runs in the
// dbcanvas-clustercadet image (`make clustercadet-image`), holds no credentials and keeps
// nothing on disk: DBCanvas polls it (clustercadet_sync.go), sends it the content packs and
// the learner's progress, runs the labs' scripts as root on the cluster's nodes from packs
// it loaded itself, and writes the progress to its data folder, so progress outlives the
// stack. Cluster Cadet never creates, destroys or redeploys a stack or a cluster.
const clusterCadetPort = 8098

var clusterCadetImage = "dbcanvas-clustercadet:" + imageRelease()

// clusterCadetRecommendedNodes is the cluster size the labs are written for; any size from 1
// works, and a skill that needs more nodes says so.
const clusterCadetRecommendedNodes = 3

// clusterCadetConfig is the node's deployment record.
type clusterCadetConfig struct {
	Image      string `json:"image"`
	Hostname   string `json:"hostname"`
	FQDN       string `json:"fqdn"`
	HTTPPort   int    `json:"httpPort"`
	Frame      string `json:"frame"`
	FrameLabel string `json:"frameLabel"`
	Profile    string `json:"profile"`
	// Active are the lab instances set up on the cluster and not yet reset. Kept here, not
	// only in memory, so a restart of DBCanvas can still put the cluster back.
	Active []clustercadet.Instance `json:"active,omitempty"`
	// BaselineAt is when the cluster's baseline was recorded on its nodes, for Reset to base.
	BaselineAt string `json:"baselineAt,omitempty"`
	// World is, per story, the last world stage planted on the cluster; a site's reset
	// checks the world is still whole, and puts back what a lab took away.
	World map[string]string `json:"world,omitempty"`
}

// clusterCadetSecrets holds the token the app accepts syncs with.
type clusterCadetSecrets struct {
	Token string `json:"token"`
}

// clusterCadetLink finds the Kubeadm Cluster a Cluster Cadet node is linked to.
func clusterCadetLink(doc designDoc, nodeID string) (designFrame, bool) {
	var found []designFrame
	for _, e := range doc.Edges {
		other := ""
		switch nodeID {
		case e.From.Node:
			other = e.To.Node
		case e.To.Node:
			other = e.From.Node
		default:
			continue
		}
		for _, f := range doc.Frames {
			if f.ID == other && f.Type == "kubeadm" {
				found = append(found, f)
			}
		}
	}
	if len(found) != 1 {
		return designFrame{}, false
	}
	return found[0], true
}

func clusterCadetIssues(doc designDoc, n designNode) []issue {
	links := 0
	for _, e := range doc.Edges {
		if e.From.Node == n.ID || e.To.Node == n.ID {
			links++
		}
	}
	f, ok := clusterCadetLink(doc, n.ID)
	if !ok {
		msg := "Cluster Cadet node " + n.Label + " needs one association line to a Kubeadm Cluster, the cluster its labs run on."
		if links > 1 {
			msg = "Cluster Cadet node " + n.Label + " is linked to more than one cluster; link it to exactly one Kubeadm Cluster."
		}
		return []issue{{Level: "error", Message: msg}}
	}
	var out []issue
	members := kubeadmMembers(f, doc)
	if len(members) == 0 {
		out = append(out, issue{Level: "error", Message: "Cluster Cadet needs a Kubeadm Cluster with nodes; " + f.Label + " has none."})
	} else if len(members) < clusterCadetRecommendedNodes {
		out = append(out, issue{Level: "warning", Message: fmt.Sprintf(
			"%s has %d node(s); Cluster Cadet works with any size, but labs about workers, draining and scheduling need %d.", f.Label, len(members), clusterCadetRecommendedNodes)})
	}
	if f.KubeadmStage != "" {
		out = append(out, issue{Level: "error", Message: "Cluster Cadet runs its labs on a Kubeadm Cluster at the Ready stage; " +
			f.Label + " is deployed only as far as " + f.KubeadmStage + "."})
	}
	for _, other := range doc.Nodes {
		if other.ID != n.ID && other.Type == "pagerpanic" {
			if pf, ok := pagerPanicLink(doc, other.ID); ok && pf.ID == f.ID {
				out = append(out, issue{Level: "error", Message: "Cluster Cadet and Pager Panic both break " + f.Label + " on purpose; give each a cluster (and a stack) of its own."})
			}
		}
	}
	for _, other := range doc.Nodes {
		if other.ID != n.ID && other.Type == "clustercadet" {
			if of, ok := clusterCadetLink(doc, other.ID); ok && of.ID == f.ID {
				out = append(out, issue{Level: "error", Message: "Two Cluster Cadet nodes are linked to " + f.Label + "; their labs would collide."})
			}
		}
	}
	set, errs := clusterCadetPacks()
	if set != nil {
		if i, ok := clusterCadetPlatformIssue(doc, f, set); ok {
			out = append(out, i)
		}
	}
	if set == nil || len(set.Packs) == 0 {
		msg := "Cluster Cadet found no content packs"
		if len(errs) > 0 {
			msg += ": " + errs[0].Error()
		}
		out = append(out, issue{Level: "error", Message: msg})
	} else {
		for _, err := range errs {
			out = append(out, issue{Level: "warning", Message: "Cluster Cadet content pack left out: " + err.Error()})
		}
	}
	out = append(out, issue{Level: "info", Message: "Cluster Cadet's labs change the cluster (some on purpose); the learner's progress is kept in DBCanvas's data folder, so the stack can be destroyed and deployed again at any time."})
	return out
}

// clusterCadetPlatformIssue tells, before a deploy, which skills will stay locked on the cluster as
// designed: those that need VM nodes (AppArmor, Falco, gVisor) when the members run in containers,
// and those that need one pod network when the cluster has the other. The probe at link time has the
// last word; this is what the design already says.
func clusterCadetPlatformIssue(doc designDoc, f designFrame, set *clustercadet.Set) (issue, bool) {
	frames := map[string]designFrame{}
	for _, fr := range doc.Frames {
		frames[fr.ID] = fr
	}
	vm := true
	for _, m := range kubeadmMembers(f, doc) {
		if nodeRuntime(m, frames) != runtimeVM {
			vm = false
		}
	}
	cni := kubeadmCNI(f)
	var needVM, needCilium, needCalico []string
	for _, p := range set.Packs {
		for _, sk := range p.Skills {
			vmOnly, cil, cal := false, false, false
			for _, c := range sk.Needs.Capabilities {
				switch c {
				case "runtime.vm", "runtime.runsc", "kernel.apparmor", "kernel.btf":
					vmOnly = !vm
				case "cni.cilium":
					cil = cni != "cilium"
				case "cni.calico":
					cal = cni != "calico"
				}
			}
			switch {
			case vmOnly:
				needVM = append(needVM, sk.Title)
			case cil:
				needCilium = append(needCilium, sk.Title)
			case cal:
				needCalico = append(needCalico, sk.Title)
			}
		}
	}
	verb := func(l []string) string {
		if len(l) == 1 {
			return " needs "
		}
		return " need "
	}
	var parts []string
	if len(needVM) > 0 {
		parts = append(parts, strings.Join(needVM, ", ")+verb(needVM)+"VM nodes (set Runs on: VM in "+f.Label+"'s properties, or use the template with VM nodes)")
	}
	if len(needCilium) > 0 {
		parts = append(parts, strings.Join(needCilium, ", ")+verb(needCilium)+"the Cilium pod network")
	}
	if len(needCalico) > 0 {
		parts = append(parts, strings.Join(needCalico, ", ")+verb(needCalico)+"the Calico pod network")
	}
	if len(parts) == 0 {
		return issue{}, false
	}
	return issue{Level: "info", Message: "Cluster Cadet skills that stay locked on " + f.Label + " as designed: " + strings.Join(parts, "; ") + "."}, true
}

// ---------------------------------------------------------------- packs

// clusterCadetPackDirs are where packs are read from, first match wins: CLUSTERCADET_PACKS,
// which the service points at the unpacked bundle (bundle.go), then the repository's own
// for a development run from a checkout.
func clusterCadetPackDirs() []string {
	dirs := []string{}
	if d := os.Getenv("CLUSTERCADET_PACKS"); d != "" {
		dirs = append(dirs, d)
	}
	return append(dirs, "../clustercadet/packs", "clustercadet/packs")
}

var clusterCadetPackCache = struct {
	sync.Mutex
	dir   string
	stamp string
	set   *clustercadet.Set
	errs  []error
}{}

// clusterCadetPacks loads the packs, re-reading them only when a file changed, so an edit
// reaches the app on its next sync without anything being restarted.
func clusterCadetPacks() (*clustercadet.Set, []error) {
	for _, dir := range clusterCadetPackDirs() {
		manifests, _ := filepath.Glob(filepath.Join(dir, "*", "pack.yaml"))
		if len(manifests) == 0 {
			continue
		}
		var files []string
		filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, p)
			}
			return nil
		})
		sort.Strings(files)
		stamp := ""
		for _, f := range files {
			if fi, err := os.Stat(f); err == nil {
				stamp += f + strconv.FormatInt(fi.ModTime().UnixNano(), 10) + strconv.FormatInt(fi.Size(), 10)
			}
		}
		c := &clusterCadetPackCache
		c.Lock()
		defer c.Unlock()
		if c.dir != dir || c.stamp != stamp {
			c.set, c.errs = clustercadet.LoadDir(dir)
			c.dir, c.stamp = dir, stamp
		}
		return c.set, c.errs
	}
	return nil, []error{fmt.Errorf("no content pack directory found (%v)", clusterCadetPackDirs())}
}

// ---------------------------------------------------------------- progress

var clusterCadetStores = struct {
	sync.Mutex
	m map[string]*clustercadet.Store
}{m: map[string]*clustercadet.Store{}}

// clusterCadetStore is a profile's progress folder, <data>/clustercadet/<profile>.
func clusterCadetStore(profile string) (*clustercadet.Store, error) {
	if profile == "" {
		profile = "default"
	}
	clusterCadetStores.Lock()
	defer clusterCadetStores.Unlock()
	if s, ok := clusterCadetStores.m[profile]; ok {
		return s, nil
	}
	dir, err := dataDir()
	if err != nil {
		return nil, err
	}
	s, err := clustercadet.NewStore(dir, profile)
	if err != nil {
		return nil, err
	}
	clusterCadetStores.m[profile] = s
	return s, nil
}

// ---------------------------------------------------------------- the cluster

// clusterCadetNode is one node of the linked cluster.
type clusterCadetNode struct {
	Host   string `json:"host"`
	Role   string `json:"role"` // "control-plane" or "worker"
	NodeID string `json:"nodeId"`
	id     string // the container (or VM) id
}

type clusterCadetCluster struct {
	Version      string   `json:"version"`
	CNI          string   `json:"cni"`
	ControlPlane string   `json:"controlPlane"`
	Workers      []string `json:"workers"`
	Error        string   `json:"error,omitempty"`
	// Capabilities are what every node of the cluster can run (clustercadet.Capabilities),
	// once Probed; a skill that needs one the cluster lacks is not offered.
	Capabilities []string `json:"capabilities,omitempty"`
	Probed       bool     `json:"probed,omitempty"`
}

// clusterCadetResolve resolves the frame's running nodes.
func (a *App) clusterCadetResolve(st Stack, doc designDoc, f designFrame) ([]clusterCadetNode, clusterCadetCluster, error) {
	hosts := stackHostnames(doc)
	cl := clusterCadetCluster{CNI: "calico", Version: f.KubeadmVersion}
	if f.KubeadmCNI != "" {
		cl.CNI = f.KubeadmCNI
	}
	var nodes []clusterCadetNode
	for i, m := range kubeadmMembers(f, doc) {
		dep, err := a.store.GetDeployment(st.ID, m.ID)
		if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			return nil, cl, fmt.Errorf("%s is not running", m.Label)
		}
		var cfg kubeadmConfig
		json.Unmarshal(dep.Config, &cfg)
		host := firstNonEmpty(cfg.Hostname, hosts[m.ID])
		if cfg.Version != "" {
			cl.Version = cfg.Version
		}
		if cfg.CNI != "" {
			cl.CNI = cfg.CNI
		}
		role := "worker"
		if i == 0 {
			role = "control-plane"
			cl.ControlPlane = host
		} else {
			cl.Workers = append(cl.Workers, host)
		}
		nodes = append(nodes, clusterCadetNode{Host: host, Role: role, NodeID: m.ID, id: dep.ContainerID})
	}
	if cl.ControlPlane == "" {
		return nil, cl, fmt.Errorf("%s has no nodes", f.Label)
	}
	return nodes, cl, nil
}

// ---------------------------------------------------------------- provisioning

// clusterCadetStale reports whether a running Cluster Cadet node was created from an older
// build of its image than the one tagged now. A deploy then provisions it again: the app
// keeps nothing (progress is in the data folder, labs on the cluster are kept in its
// deployment record), so a newer build reaches the learner without destroying the stack.
func (a *App) clusterCadetStale(ctx context.Context, d Deployment) bool {
	if d.State != DeployRunning || d.ContainerID == "" {
		return false
	}
	var dk *Docker
	switch e := a.engCtx(ctx).(type) {
	case *Docker:
		dk = e
	case *engineRouter:
		dk = e.dockerFor(d.ContainerID)
	}
	if dk == nil {
		return false
	}
	want, err := dk.ImageID(ctx, clusterCadetImage)
	if err != nil || want == "" {
		return false
	}
	have, err := dk.ContainerImageID(ctx, d.ContainerID)
	return err == nil && have != "" && have != want
}

func (a *App) provisionClusterCadet(st Stack, n designNode, doc designDoc) {
	domain := envOr("DOMAIN", "example.net")
	host := firstNonEmpty(stackHostnames(doc)[n.ID], sanitizeName(n.Label))
	cfg := clusterCadetConfig{Image: clusterCadetImage, Hostname: host, FQDN: fqdnOf(host, domain), Profile: "default"}
	sec := clusterCadetSecrets{Token: randHex(16)}
	secJSON := mustJSON(sec)
	// A redeploy keeps the port and the labs still on the cluster.
	if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil && len(dep.Config) > 0 {
		var old clusterCadetConfig
		if json.Unmarshal(dep.Config, &old) == nil {
			cfg.HTTPPort, cfg.Active = old.HTTPPort, old.Active
			cfg.Profile = firstNonEmpty(old.Profile, cfg.Profile)
		}
	}
	f, ok := clusterCadetLink(doc, n.ID)
	if !ok {
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployError, Config: mustJSON(cfg), Secrets: secJSON})
		return
	}
	cfg.Frame, cfg.FrameLabel = f.ID, f.Label
	a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployPending, Config: mustJSON(cfg), Secrets: secJSON})

	ctx, endScope := a.deployScope(st.ID, a.nodeEngine(st, n.Type))
	go func() {
		defer endScope()
		pr := a.pxcNewProg(st.ID, n.ID)
		a.store.SetDeploymentState(st.ID, n.ID, DeployProvisioning)
		if err := a.ensureImage(ctx, a.engCtx(ctx), clusterCadetImage, pr.logln); err != nil {
			pr.fail("%v", err)
			return
		}
		set, errs := clusterCadetPacks()
		for _, err := range errs {
			pr.logln("content pack: " + err.Error())
		}
		if set == nil || len(set.Packs) == 0 {
			pr.fail("no content packs")
			return
		}
		if _, err := clusterCadetStore(cfg.Profile); err != nil {
			pr.fail("progress folder: %v", err)
			return
		}
		pr.phase("Waiting for Intranet to be ready", 10)
		_, intranetIP, err := a.waitIntranet(ctx, st.ID, doc, deployTimeout())
		if err != nil {
			pr.fail("%v", err)
			return
		}
		pr.phase("Waiting for the Kubeadm Cluster", 25)
		if err := a.waitClusterCadetCluster(ctx, st, doc, f, deployTimeout()); err != nil {
			pr.fail("%v", err)
			return
		}
		pr.phase("Creating container", 55)
		name := containerName(st.ID, n.ID)
		if cid, ok, _ := a.engCtx(ctx).ContainerByName(ctx, name); ok {
			a.engCtx(ctx).ContainerRemove(ctx, cid)
		}
		id, err := a.engCtx(ctx).ContainerCreate(ctx, ContainerSpec{
			Name: name, Image: clusterCadetImage, Hostname: host,
			Env:     []string{"PORT=" + strconv.Itoa(clusterCadetPort), "CLUSTERCADET_TOKEN=" + sec.Token},
			Network: networkName(st.ID), Aliases: []string{host},
			PublishMap: []PortMap{{ContainerPort: clusterCadetPort, HostPort: cfg.HTTPPort, Auto: true}},
			DNS:        []string{intranetIP}, DNSSearch: []string{domain},
		})
		if err != nil {
			pr.fail("create container: %v", err)
			return
		}
		if err := a.engCtx(ctx).ContainerStart(ctx, id); err != nil {
			pr.fail("start container: %v", err)
			return
		}
		if hp, e := a.engCtx(ctx).ContainerPort(ctx, id, fmt.Sprintf("%d/tcp", clusterCadetPort)); e == nil {
			if p, e2 := strconv.Atoi(hp); e2 == nil {
				cfg.HTTPPort = p
			}
		}
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: id, State: DeployProvisioning, Config: mustJSON(cfg), Secrets: secJSON})
		pr.phase("Waiting for the app", 80)
		if err := a.waitClusterCadetHealthy(ctx, id, 90*time.Second); err != nil {
			pr.fail("the app did not start: %v", err)
			return
		}
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: id, State: DeployRunning, Config: mustJSON(cfg), Secrets: secJSON})
		a.reconcileStackDNS(ctx, st.ID)
		pr.logln(fmt.Sprintf("Cluster Cadet on http://localhost:%d, labs on %s, progress in profile %q", cfg.HTTPPort, f.Label, cfg.Profile))
		pr.phase("Running", 100)
		pr.p.Message = "provisioned"
		pr.save()
	}()
}

// waitClusterCadetCluster waits for every member of the frame to be running.
func (a *App) waitClusterCadetCluster(ctx context.Context, st Stack, doc designDoc, f designFrame, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, _, err := a.clusterCadetResolve(st, doc, f); err == nil {
			return nil
		} else if time.Now().After(deadline) {
			return fmt.Errorf("the Kubeadm Cluster %s is not running: %v", f.Label, err)
		}
		for _, m := range kubeadmMembers(f, doc) {
			if dep, err := a.store.GetDeployment(st.ID, m.ID); err == nil && dep.State == DeployError {
				return fmt.Errorf("%s failed to deploy", m.Label)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// waitClusterCadetHealthy waits for the app to answer. The image is distroless, so the
// check is the binary's own -healthcheck flag.
func (a *App) waitClusterCadetHealthy(ctx context.Context, containerID string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"/clustercadet", "-healthcheck"}, nil)
		if err == nil && res.Code == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("no answer within %s", timeout)
}
