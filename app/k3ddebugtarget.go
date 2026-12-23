package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// k3ddebugtarget.go: which debugger belongs to a frame, how to reach it, and how the paths compiled
// into the operator map onto its source on the node.
//
// The debugger is reached not through the port published to the host, which exists for an external
// IDE and is out of the app's reach, but as a NodePort Service (k3dDebugService): a k3s node's
// InternalIP on :30400 is an address on the stack network. This is also why --only-same-user=false
// is in the patch: Delve refuses a peer it cannot prove is the same user unless it is loopback.

// k3dDebugTarget is one frame's debugger, resolved: where to dial it, what was compiled into it,
// and what to say to the cluster it manages.
type k3dDebugTarget struct {
	StackID     int64  `json:"stackId"`
	StackName   string `json:"stackName"`
	FrameID     string `json:"frameId"`
	Label       string `json:"label"`
	Operator    string `json:"operator"`
	OperatorVer string `json:"operatorVer"`
	Cluster     string `json:"cluster"`
	Namespace   string `json:"namespace"`
	CR          string `json:"cr"` // the custom resource a reconcile is forced on
	// CRNamespace is its namespace when that is not the operator's (a cluster-wide operator).
	CRNamespace string `json:"crNamespace,omitempty"`
	Deployment  string `json:"-"`        // the operator Deployment, = the repo name
	SrcDir      string `json:"-"`        // /root/<repo>-<ver> on the server node
	BuildDir    string `json:"buildDir"` // /go/src/github.com/percona/<repo>, the DWARF prefix
	ServerID    string `json:"-"`        // the k3s server node's container
	HostPort    int    `json:"hostPort"`
	NodePort    int    `json:"nodePort"`
	Status      string `json:"debugStatus"` // k3dConfig.DebugStatus: "listening" when it is up
}

func (t k3dDebugTarget) key() string { return fmt.Sprintf("%d/%s", t.StackID, t.FrameID) }

// k3dDebugResolveTarget reads a frame's record and turns it into a target. The error says which of
// the ways it can be unavailable applies, because they need different answers: a cluster that is not
// running, an operator that runs its release build, and a debugger that failed to attach at deploy
// time. What the design asked for does not matter: an operator can be put under the debugger on a
// running cluster, and taken out again (opdmake.go).
func (a *App) k3dDebugResolveTarget(st Stack, doc designDoc, frameID string) (k3dDebugTarget, error) {
	var frame designFrame
	for _, f := range doc.Frames {
		if f.ID == frameID && (f.Type == "k3d" || f.Type == "kubeadm") {
			frame = f
		}
	}
	if frame.ID == "" {
		return k3dDebugTarget{}, fmt.Errorf("K3D cluster not found")
	}
	var cfg k3dConfig
	var serverID string
	if frame.Type == "kubeadm" {
		_, dep, err := a.k8sFrameAndServer(st, doc, frameID)
		if err != nil {
			return k3dDebugTarget{}, err
		}
		var c kubeadmConfig
		json.Unmarshal(dep.Config, &c)
		cfg, serverID = k3dConfig{Cluster: c.Cluster, opdConfig: c.opdConfig}, dep.ContainerID
	} else {
		var ok bool
		if cfg, serverID, ok = a.k3dServerConfig(st.ID, doc, frameID); !ok {
			return k3dDebugTarget{}, fmt.Errorf("the K3D cluster %s is not running", frame.Label)
		}
	}
	t := k3dDebugTarget{StackID: st.ID, StackName: st.Name, FrameID: frameID, Label: frame.Label, Cluster: cfg.Cluster, ServerID: serverID}
	if m := cfg.OpdMade; m != nil {
		t.Operator, t.OperatorVer, t.Namespace, t.Deployment = m.Operator, m.Version, m.Namespace, m.Deployment
		t.CR, t.SrcDir, t.BuildDir, t.HostPort, t.NodePort, t.Status = m.CR, m.SrcDir, m.BuildDir, m.HostPort, m.NodePort, "listening"
		if m.CRNamespace != m.Namespace {
			t.CRNamespace = m.CRNamespace
		}
		if t.CR == "" && frame.Type == "k3d" && m.Operator == strings.TrimSpace(frame.K3DOperator) {
			t.CR = k3dCRName(frame)
		}
		return t, nil
	}
	if cfg.DebugStatus == "" {
		return k3dDebugTarget{}, fmt.Errorf(
			"the operator of %s runs its release build. Make debuggable restarts it under the debugger", frame.Label)
	}
	if cfg.DebugStatus != "listening" {
		return k3dDebugTarget{}, fmt.Errorf("the debugger on %s is not listening: %s", frame.Label, cfg.DebugStatus)
	}
	t.Operator, t.OperatorVer, t.Namespace, t.Deployment = cfg.Operator, cfg.OperatorVer, cfg.Namespace, k3dOperatorRepos[cfg.Operator]
	t.CR, t.SrcDir, t.BuildDir, t.HostPort, t.NodePort, t.Status = k3dCRName(frame), cfg.OperatorSrc, cfg.DebugBuildDir, cfg.DebugPort, cfg.DebugNodePort, cfg.DebugStatus
	return t, nil
}

// k3dDebugDialAddr is the address of the frame's Delve listener from inside the app: a k3s node's
// own address on the stack network, on the NodePort in front of the operator pod.
func (a *App) k3dDebugDialAddr(ctx context.Context, t k3dDebugTarget) (string, error) {
	ip := a.k3dNodeIP(ctx, t.ServerID)
	if ip == "" {
		return "", fmt.Errorf("could not read the k3s node's address")
	}
	port := t.NodePort
	if port == 0 {
		port = k3dDebugNodePort
	}
	return net.JoinHostPort(ip, strconv.Itoa(port)), nil
}

// k3dDebugBuildPath turns a repo-relative path into the one compiled into the binary. The
// operator was built in a container at /go/src/github.com/percona/<repo>, so that is the prefix
// in its DWARF and the only path Delve resolves a breakpoint against.
//
// This is the same mapping an IDE does with substitutePath — done here instead, which is why the
// panel needs no configuration at all.
func k3dDebugBuildPath(buildDir, rel string) string {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	if buildDir == "" {
		return rel
	}
	return strings.TrimSuffix(buildDir, "/") + "/" + rel
}

// k3dDebugRelPath is the inverse, and reports false for a path outside the operator's own source:
// a frame in controller-runtime or the standard library comes from the module cache, which is in
// the build container that no longer exists. Those frames are shown without source rather than
// hidden — the call stack is worth reading either way.
func k3dDebugRelPath(buildDir, p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" || buildDir == "" {
		return "", false
	}
	prefix := strings.TrimSuffix(buildDir, "/") + "/"
	if !strings.HasPrefix(p, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(p, prefix)
	if rel == "" || strings.Contains(rel, "..") {
		return "", false
	}
	return rel, true
}

// k3dDebugLooksLikeCall reports whether an expression would make Delve run code. Deliberately
// crude — it errs towards asking — and it only gates the default; the session can allow calls.
func k3dDebugLooksLikeCall(expr string) bool {
	depth := 0
	for i := 0; i < len(expr); i++ {
		switch expr[i] {
		case '(':
			// A cast — (*foo)(x) or (int)(y) — also has parentheses, but so does a call, and
			// telling them apart needs the parser Delve already has. Ask instead of guessing.
			if depth == 0 && i > 0 && !strings.ContainsRune(" \t+-*/<>=!&|,([{", rune(expr[i-1])) {
				return true
			}
			depth++
		case ')':
			depth--
		}
	}
	return false
}
