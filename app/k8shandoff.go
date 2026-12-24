package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// k8shandoff.go: what the Kubernetes States page can send where. The page asks once per source what
// the cluster's other pages can do with it (its nodes as DBCanvas knows them, the operator's
// debugger, the editors, the capture job).

// k8sHandoffNode is a Kubernetes node as a node of the stack.
type k8sHandoffNode struct {
	NodeID string `json:"nodeId"`
	Label  string `json:"label"`
}

// k8sHandoffFacts is what the other pages can do with a source.
type k8sHandoffFacts struct {
	Kind      string                    `json:"kind"`                // live | dump | upload | rec | kc
	Frame     string                    `json:"frame,omitempty"`     // live: k3d | kubeadm
	StackID   int64                     `json:"stackId,omitempty"`   // live
	FrameID   string                    `json:"frameId,omitempty"`   // live
	Server    string                    `json:"server,omitempty"`    // live: the node with kubectl
	Nodes     map[string]k8sHandoffNode `json:"nodes"`               // by the name Kubernetes gives it
	Operator  string                    `json:"operator,omitempty"`  // the frame's operator
	Debug     bool                      `json:"debug,omitempty"`     // the operator runs under the debugger
	Resource  string                    `json:"resource,omitempty"`  // the custom resource the cr.yaml form edits: kind/ns/name
	Editors   bool                      `json:"editors,omitempty"`   // Secrets and ConfigMaps can be edited
	PodShell  bool                      `json:"podShell,omitempty"`  // a console can be opened in a pod
	CanTake   bool                      `json:"canCapture"`          // pt-k8s-debug-collector can run against it
	Capture   *captureState             `json:"capture,omitempty"`   // that job, when one ran since the start
	CaptureID int64                     `json:"captureId,omitempty"` // dump: the kept capture
}

// k3dCREditKinds are the kinds the cr.yaml form edits, by operator.
var k3dCREditKinds = map[string]string{
	"pxc": "PerconaXtraDBCluster", "ps": "PerconaServerMySQL", "psmdb": "PerconaServerMongoDB", "pg": "PerconaPGCluster",
}

// k8sHandoffOf reads the facts of a source from the stack's own records; it asks the cluster nothing.
func (a *App) k8sHandoffOf(s *k8sSource) k8sHandoffFacts {
	f := k8sHandoffFacts{Kind: s.Kind, Operator: s.Operator, Nodes: map[string]k8sHandoffNode{}}
	if s.Kind == "dump" {
		f.CaptureID, _ = strconv.ParseInt(strings.TrimPrefix(s.ID, "dump:"), 10, 64)
	}
	if s.Kind != "live" {
		return f
	}
	f.StackID, f.FrameID, f.Server = s.StackID, s.FrameID, s.Dep.NodeID
	st, err := a.store.GetStack(s.StackID)
	if err != nil {
		return f
	}
	doc := buildDoc(st)
	for _, fr := range doc.Frames {
		if fr.ID == s.FrameID {
			f.Frame = fr.Type
		}
	}
	for _, n := range doc.Nodes {
		if n.FrameID != s.FrameID {
			continue
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			continue
		}
		// A k3s node is named after its container, a kubeadm one after its host name.
		var cfg struct{ Container, Hostname string }
		json.Unmarshal(dep.Config, &cfg)
		for _, name := range []string{cfg.Container, cfg.Hostname, n.Label} {
			if _, had := f.Nodes[name]; name != "" && !had {
				f.Nodes[name] = k8sHandoffNode{NodeID: n.ID, Label: orDefault(n.Label, n.ID)}
			}
		}
	}
	f.CanTake = true
	if v, ok := a.captures.Load(k8sCollectKey(s.StackID, s.FrameID)); ok {
		f.Capture = v.(*captureState)
	}
	if f.Frame != "k3d" {
		return f
	}
	// The last step of a deploy writes the record again without the container's name.
	for container, c := range a.containerLabels(map[int64]bool{st.ID: true}) {
		if n, ok := f.Nodes[c.Label]; ok {
			if _, had := f.Nodes[container]; !had {
				f.Nodes[container] = n
			}
		}
	}
	f.Editors, f.PodShell = true, true
	var cfg k3dConfig
	json.Unmarshal(s.Dep.Config, &cfg)
	if kind := k3dCREditKinds[cfg.Operator]; kind != "" && cfg.ClusterName != "" {
		f.Resource = kind + "/" + cfg.Namespace + "/" + cfg.ClusterName
	}
	if _, err := a.k3dDebugResolveTarget(st, doc, s.FrameID); err == nil {
		f.Debug = true
	}
	return f
}

func (a *App) handleK8sHandoff(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, a.k8sHandoffOf(s))
}
