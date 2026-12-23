// Package engine is Cluster Cadet's learning engine: the skill map, the stages a skill goes
// through (learn, memorize, guided lab, gate), typed cards, the review queue and the sync
// with DBCanvas. It knows only the general building blocks; every topic comes from the
// content packs DBCanvas sends.
package engine

import "encoding/json"

// SyncRequest is what DBCanvas posts to /api/dbcanvas/sync every few seconds.
type SyncRequest struct {
	Stack   Stack   `json:"stack"`
	Nodes   []Node  `json:"nodes"`
	Cluster Cluster `json:"cluster"`
	// CatalogHash names the packs DBCanvas has loaded; Catalog comes only when asked for.
	CatalogHash   string   `json:"catalogHash"`
	Catalog       *Catalog `json:"catalog,omitempty"`
	CatalogErrors []string `json:"catalogErrors,omitempty"`
	// Progress is the learner's saved progress (progress.json), sent when asked for.
	Progress      json.RawMessage `json:"progress,omitempty"`
	ProgressError string          `json:"progressError,omitempty"`
	// ProgressRev is the newest progress revision DBCanvas has written; EventsAck the
	// highest event sequence it has appended to attempts.jsonl.
	ProgressRev int64 `json:"progressRev"`
	EventsAck   int64 `json:"eventsAck"`
	// TZOffset is the DBCanvas host's offset from UTC in seconds, so days and streaks are
	// the learner's days.
	TZOffset int      `json:"tzOffset"`
	Results  []Result `json:"results"`
}

// Stack names the stack and the cluster the app is linked to.
type Stack struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Frame string `json:"frame"`
}

// Node is one node of the linked cluster; NodeID is what a terminal request names.
type Node struct {
	Host   string `json:"host"`
	Role   string `json:"role"`
	NodeID string `json:"nodeId"`
}

// Cluster is what DBCanvas knows about the linked cluster.
type Cluster struct {
	Version      string   `json:"version"`
	CNI          string   `json:"cni"`
	ControlPlane string   `json:"controlPlane"`
	Workers      []string `json:"workers"`
	Error        string   `json:"error,omitempty"`
	// Capabilities are what DBCanvas found the cluster can run (kernel.apparmor, cni.cilium,
	// …); nil when it has not probed yet.
	Capabilities []string `json:"capabilities,omitempty"`
	// Probed says the capabilities were probed, so a missing one is really missing.
	Probed bool `json:"probed,omitempty"`
}

// Action is one piece of work the app asks DBCanvas to do on the cluster.
type Action struct {
	ID       string `json:"id"`
	Op       string `json:"op"` // health | setup | check | reset | repair | world | actor | audit | cleanup
	Lab      string `json:"lab,omitempty"`
	Seed     int64  `json:"seed,omitempty"`
	Instance string `json:"instance,omitempty"`
	// Story and Site set a lab up as a story site; Stage is the world stage to plant; Seq
	// the actor sequence to run.
	Story string `json:"story,omitempty"`
	Site  string `json:"site,omitempty"`
	Stage string `json:"stage,omitempty"`
	Seq   string `json:"seq,omitempty"`
	// Checks limits a check to these checks (1-based), for "Check this step"; empty runs them all.
	Checks []int `json:"checks,omitempty"`
	// Context is the kubeconfig context a rush ticket works in: DBCanvas creates it (its own
	// user, the ticket's namespace) as it sets the ticket up, and leaves another one current.
	Context string `json:"context,omitempty"`
}

// Result is the state of one action, resent by DBCanvas until acknowledged.
type Result struct {
	ID     string        `json:"id"`
	Op     string        `json:"op"`
	Done   bool          `json:"done"`
	OK     bool          `json:"ok"`
	Error  string        `json:"error,omitempty"`
	Lab    *LabView      `json:"lab,omitempty"`
	Checks []CheckResult `json:"checks,omitempty"`
	// Seen is, per operation a step expects, whether Kubernetes States saw it.
	Seen   map[string]bool `json:"seen,omitempty"`
	Health *Health         `json:"health,omitempty"`
	// Evidence is a passed story site's evidence, by ID; Actor an actor sequence's requests;
	// Lines audit lines.
	Evidence map[string]string `json:"evidence,omitempty"`
	Actor    []ActorRequest    `json:"actor,omitempty"`
	Lines    []string          `json:"lines,omitempty"`
}

// ActorRequest is one request the story's actor made.
type ActorRequest struct {
	Verb    string `json:"verb"`
	Object  string `json:"object"`
	Allowed bool   `json:"allowed"`
	Output  string `json:"output,omitempty"`
	At      string `json:"at"`
}

// LabView is a lab as set up on the cluster, with its variables filled in.
type LabView struct {
	Lab        string   `json:"lab"`
	Instance   string   `json:"instance"`
	Title      string   `json:"title"`
	Task       string   `json:"task"`
	Hints      []string `json:"hints,omitempty"`
	Scope      string   `json:"scope"`
	TargetTime int      `json:"targetTime"`
	Node       string   `json:"node,omitempty"` // the node a node-scope lab is about
	Solution   Solution `json:"solution"`
	Docs       []Link   `json:"docs,omitempty"`
	Checks     []string `json:"checks,omitempty"` // the check names, before any has run
	// Explains say why each check matters and its usual cause, in the checks' order.
	Explains []string `json:"explains,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	// Steps split the task into sub-steps, each naming its checks by 1-based number.
	Steps []LabStep `json:"steps,omitempty"`
}

// LabStep is one sub-step of a lab and the checks (1-based) that test it.
type LabStep struct {
	Title  string `json:"title"`
	Checks []int  `json:"checks"`
	// Expect is what Kubernetes States in DBCanvas should see happen: "drain node-2".
	Expect string `json:"expect,omitempty"`
}

// Solution is a lab's reference answer, shown in the debrief.
type Solution struct {
	Imperative []string `json:"imperative,omitempty"`
	YAML       string   `json:"yaml,omitempty"`
	Tip        string   `json:"tip,omitempty"`
}

// CheckResult is one check of a lab.
type CheckResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Health is what the preflight found on the cluster.
type Health struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
}

// SyncResponse is the app's answer to a sync.
type SyncResponse struct {
	Actions      []Action          `json:"actions"`
	Ack          []string          `json:"ack"`
	NeedCatalog  bool              `json:"needCatalog"`
	NeedProgress bool              `json:"needProgress"`
	Progress     json.RawMessage   `json:"progress,omitempty"`
	ProgressRev  int64             `json:"progressRev,omitempty"`
	Events       []json.RawMessage `json:"events,omitempty"`
	// Active is every lab instance the app still owns; DBCanvas resets any other.
	Active []string `json:"active"`
	Soon   bool     `json:"soon,omitempty"`
}
