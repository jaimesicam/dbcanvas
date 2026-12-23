package main

import (
	"context"
	"time"
)

// opdtypes.go: the shapes the parts of the Operator Debugger share. The unit is the pass: one run of
// one controller's Reconcile for one object. docs/OPERATOR_DEBUGGER.md says what each means to a user.

// ---------------------------------------------------------------- markers

// opdMarker is a place in the operator's code with a behaviour. trace reads and lets it run, stop
// halts, once halts one time and removes itself.
type opdMarker struct {
	ID     string   `json:"id"`   // opdMarkerID: "fn:<delve function spec>", "src:<file>:<line>", "watch:<expr>"
	Kind   string   `json:"kind"` // trace | stop | once
	Func   string   `json:"func,omitempty"`
	File   string   `json:"file,omitempty"` // relative to the operator's source, or "mod:<path>" / "std:<path>"
	Line   int      `json:"line,omitempty"`
	Return bool     `json:"return,omitempty"` // at the function's returns instead of its first line
	Cond   string   `json:"cond,omitempty"`   // a Go expression in the marker's scope
	Hit    string   `json:"hit,omitempty"`    // Delve's hit condition: "== 3", "> 10", "% 5"
	Object string   `json:"object,omitempty"` // "ns/name": only for passes over this object
	Exprs  []string `json:"exprs,omitempty"`
	Label  string   `json:"label,omitempty"`
	Group  string   `json:"group,omitempty"` // "" (placed by hand) | step | api | reads | db | exec | recipe:<id> | error | panic
	Step   string   `json:"step,omitempty"`  // the reconcile map's step it belongs to
	Watch  string   `json:"watch,omitempty"` // stop when the value of this expression is written
	Frame  *int     `json:"frame,omitempty"` // for Watch: the frame of the current stop that has it
	Off    bool     `json:"off,omitempty"`   // kept, not armed

	Verified bool   `json:"verified"`
	Message  string `json:"message,omitempty"` // why it is not armed, or where Delve moved it
	Hits     uint64 `json:"hits"`
	AtLine   int    `json:"atLine,omitempty"` // where it really is
	AtFile   string `json:"atFile,omitempty"`
	By       string `json:"by,omitempty"`

	twin *opdMarker  // the trace marker whose place this stop took
	at   *opdWatchAt // for Watch: where the value lives
	seen uint64      // times it was reached with its condition true and for its object
}

// ---------------------------------------------------------------- the reconcile map

type opdStep struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"` // "Users"
	Func  string    `json:"func"` // delve spec: pxc.(*ReconcilePerconaXtraDBCluster).reconcileUsers
	Hint  string    `json:"hint,omitempty"`
	File  string    `json:"file,omitempty"`
	Line  int       `json:"line,omitempty"`
	From  string    `json:"from"`            // curated | derived
	Why   string    `json:"why,omitempty"`   // why it does not resolve
	Steps []opdStep `json:"steps,omitempty"` // one level down
	Calls []int     `json:"calls,omitempty"` // derived: the lines it is called from in the function above it
}

type opdController struct {
	Name      string    `json:"name"` // the controller's name in metrics and logs, e.g. "pxc-controller"
	Label     string    `json:"label"`
	Kind      string    `json:"kind"` // the resource it reconciles
	Reconcile string    `json:"reconcile"`
	File      string    `json:"file,omitempty"`
	Line      int       `json:"line,omitempty"`
	Main      bool      `json:"main,omitempty"`
	Steps     []opdStep `json:"steps"`
}

// ---------------------------------------------------------------- passes

type opdWhy struct {
	Text       string   `json:"text"`           // "ConfigMap cluster1-pxc changed"
	How        string   `json:"how"`            // traced | read | inferred
	Kind       string   `json:"kind,omitempty"` // change | forced | resync | retry | requeue | start | unknown
	Candidates []string `json:"candidates,omitempty"`
	UID        string   `json:"uid,omitempty"` // the object behind it, in Kubernetes States
	Seq        int64    `json:"seq,omitempty"` // the change behind it, in its journal
}

// opdCall is one thing a pass did: a call to the API server, a statement to a database, an exec.
type opdCall struct {
	ID      string        `json:"id"`
	Group   string        `json:"group"` // api | db | exec
	Verb    string        `json:"verb"`  // Get List Create Update Patch Delete StatusUpdate StatusPatch | Exec Query | Run
	Kind    string        `json:"kind,omitempty"`
	NS      string        `json:"ns,omitempty"`
	Name    string        `json:"name,omitempty"`
	Host    string        `json:"host,omitempty"` // for db: resolved to a pod or Service name when known
	Text    string        `json:"text,omitempty"` // the statement or command, masked
	Step    string        `json:"step,omitempty"`
	Start   int64         `json:"start"`   // unix ms (float precision in StartUS)
	StartUS int64         `json:"startUs"` // µs from the start of the pass
	DurUS   int64         `json:"durUs"`   // -1 while running or unknown
	Err     string        `json:"err,omitempty"`
	Noop    bool          `json:"noop,omitempty"`   // the write changed nothing
	Diff    []opdDiffLine `json:"diff,omitempty"`   // for a write: what was there against what was sent
	Before  string        `json:"before,omitempty"` // YAML, masked
	Sent    string        `json:"sent,omitempty"`
	File    string        `json:"file,omitempty"` // the operator's own line that made the call
	Line    int           `json:"line,omitempty"`
	Func    string        `json:"func,omitempty"`
	Kubectl string        `json:"kubectl,omitempty"` // the same by hand
}

type opdDiffLine struct {
	Op   string `json:"op"` // " " | "-" | "+" | "@"
	Text string `json:"text"`
}

type opdStepRun struct {
	Step    string     `json:"step"` // opdStep.ID
	Name    string     `json:"name"`
	Func    string     `json:"func"`
	Depth   int        `json:"depth"`
	StartUS int64      `json:"startUs"`
	DurUS   int64      `json:"durUs"` // -1 while running
	Err     string     `json:"err,omitempty"`
	Values  []opdNamed `json:"values,omitempty"` // expressions of trace markers, masked
	File    string     `json:"file,omitempty"`
	Line    int        `json:"line,omitempty"`
	Marker  string     `json:"marker,omitempty"`
}

type opdNamed struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

type opdLogLine struct {
	At          int64      `json:"at"`    // unix ms
	Level       string     `json:"level"` // debug | info | warn | error
	Msg         string     `json:"msg"`
	Raw         string     `json:"raw"` // masked
	Err         string     `json:"err,omitempty"`
	KV          []opdNamed `json:"kv,omitempty"`
	Controller  string     `json:"controller,omitempty"`
	Object      string     `json:"object,omitempty"` // ns/name
	ReconcileID string     `json:"reconcileID,omitempty"`
	Logger      string     `json:"logger,omitempty"`
	Caller      string     `json:"caller,omitempty"`
}

// opdPass is one pass. In a list the heavy parts (Steps, Calls' YAML, Log) are left out.
type opdPass struct {
	ID          string   `json:"id"`
	How         string   `json:"how"` // traced | log | metrics : what it is known from
	Controller  string   `json:"controller"`
	Object      string   `json:"object"` // ns/name
	Kind        string   `json:"kind,omitempty"`
	Start       int64    `json:"start"` // unix ms
	DurMs       float64  `json:"durMs"` // -1 while running or unknown
	Why         opdWhy   `json:"why"`
	Did         string   `json:"did"`   // "Updated StatefulSet cluster1-pxc" | "No change" | the error
	Tone        string   `json:"tone"`  // quiet | ok | warn | danger
	Class       string   `json:"class"` // changes | errors | quiet
	Err         string   `json:"err,omitempty"`
	Requeue     string   `json:"requeue,omitempty"` // "after 5s" | "now" | ""
	Writes      int      `json:"writes"`
	Fold        int      `json:"fold,omitempty"` // how many quiet passes this row stands for
	FoldFrom    int64    `json:"foldFrom,omitempty"`
	FoldIDs     []string `json:"foldIds,omitempty"`
	ReconcileID string   `json:"reconcileID,omitempty"`
	Goroutine   int64    `json:"goroutine,omitempty"`
	PausedUS    int64    `json:"pausedUs,omitempty"` // what the markers cost this pass
	Markers     int      `json:"markers,omitempty"`  // how many different markers were hit in it
	Stopped     bool     `json:"stopped,omitempty"`  // a stop happened in it: its times mean nothing
	Kept        bool     `json:"kept,omitempty"`

	Steps    []opdStepRun `json:"steps,omitempty"`
	Calls    []opdCall    `json:"calls,omitempty"`
	Log      []opdLogLine `json:"log,omitempty"`
	Story    string       `json:"story,omitempty"`
	Chain    []opdChain   `json:"chain,omitempty"`
	Returned string       `json:"returned,omitempty"`
	By       []opdByHand  `json:"byHand,omitempty"`
}

type opdChain struct {
	Label string `json:"label"`
	Value string `json:"value,omitempty"`
	How   string `json:"how"`            // traced | read | inferred
	Call  string `json:"call,omitempty"` // opdCall.ID
	File  string `json:"file,omitempty"`
	Line  int    `json:"line,omitempty"`
	UID   string `json:"uid,omitempty"`
}

type opdByHand struct {
	Label string `json:"label"`
	Text  string `json:"text"` // the commands
	Lang  string `json:"lang"` // sh | dlv
}

// ---------------------------------------------------------------- values

// opdValue is one value as the page draws it. Ref loads its children (command "children").
type opdValue struct {
	Name     string     `json:"name"`
	Type     string     `json:"type"`
	Text     string     `json:"text"`             // the one-line reading: "Pod cluster1-pxc-2 · Running"
	Raw      string     `json:"raw,omitempty"`    // Delve's own text, when Text is a reading of it
	Reader   string     `json:"reader,omitempty"` // time | duration | quantity | intstr | bytes | labels | conditions | ref | error | object | pointer
	Expr     string     `json:"expr,omitempty"`   // the expression that names it, for watches and edits
	Ref      int        `json:"ref,omitempty"`    // > 0: has children
	Kids     []opdValue `json:"kids,omitempty"`   // children already loaded
	More     int        `json:"more,omitempty"`   // children not loaded
	Edit     bool       `json:"edit,omitempty"`
	Edited   string     `json:"edited,omitempty"`  // the value it had before the last edit: undo writes it back
	Secret   bool       `json:"secret,omitempty"`  // Text is masked; command "reveal" with Ref/Expr
	Changed  bool       `json:"changed,omitempty"` // differs from the previous stop
	Was      string     `json:"was,omitempty"`
	Object   *opdObjRef `json:"object,omitempty"` // a Kubernetes object: it has a YAML view and a cluster diff
	Shadowed bool       `json:"shadowed,omitempty"`
	Nil      bool       `json:"nil,omitempty"`
	Rows     [][]string `json:"rows,omitempty"` // for conditions: header row first

	V   *dlvVariable `json:"-"` // the variable its Kids come from, after reading through pointers and interfaces
	Seg string       `json:"-"` // how it is reached from its parent: ".Spec", "[0]", `["key"]`; "" for a value read through
}

type opdObjRef struct {
	APIVersion string `json:"apiVersion,omitempty"`
	Kind       string `json:"kind"`
	NS         string `json:"ns,omitempty"`
	Name       string `json:"name"`
	RV         string `json:"rv,omitempty"`
}

// ---------------------------------------------------------------- stops

type opdFrame struct {
	I         int    `json:"i"` // Delve's frame number
	Name      string `json:"name"`
	File      string `json:"file"` // operator: relative; dependency: mod:<module@version/file>; standard library: std:<file>
	Line      int    `json:"line"`
	HasSource bool   `json:"hasSource"`
	Own       bool   `json:"own"` // the operator's code
}

// opdStop is one halt, kept after the operator runs again.
type opdStop struct {
	N         int            `json:"n"`
	At        int64          `json:"at"`
	Until     int64          `json:"until,omitempty"` // 0 while it lasts
	Reason    string         `json:"reason"`          // marker | step | pause | panic | watch | snapshot
	Detail    string         `json:"detail,omitempty"`
	Marker    string         `json:"marker,omitempty"`
	Goroutine int64          `json:"goroutine"`
	Frames    []opdFrame     `json:"frames"`
	Cut       bool           `json:"cut,omitempty"` // there are more frames than were read
	Pass      *opdPassCard   `json:"pass,omitempty"`
	Values    []opdValue     `json:"values,omitempty"`   // kept stops only: what was open
	ValuesOf  int            `json:"valuesOf,omitempty"` // the frame they are of
	Watches   []opdValue     `json:"watches,omitempty"`
	Returned  []opdValue     `json:"returned,omitempty"` // after a step out
	Since     []opdCall      `json:"since,omitempty"`    // what the operator read and wrote since the previous stop
	By        string         `json:"by,omitempty"`
	Kept      bool           `json:"kept,omitempty"`
	Line      map[int]string `json:"-"`
}

// opdPassCard is "This pass", filled when stopped inside a Reconcile.
type opdPassCard struct {
	ID         string       `json:"id,omitempty"`
	Controller string       `json:"controller"`
	Kind       string       `json:"kind,omitempty"`
	Object     string       `json:"object"`
	Why        opdWhy       `json:"why"`
	N          int          `json:"n,omitempty"` // which pass of this session
	Start      int64        `json:"start,omitempty"`
	Generation int64        `json:"generation,omitempty"`
	Observed   int64        `json:"observed,omitempty"`
	State      string       `json:"state,omitempty"`
	Steps      []opdStepRun `json:"steps,omitempty"`
	Here       string       `json:"here,omitempty"` // opdStep.ID
	Frame      int          `json:"frame"`          // the frame of Reconcile on the stack
}

// ---------------------------------------------------------------- snapshot

type opdGo struct {
	ID      int64      `json:"id"`
	Name    string     `json:"name"`    // "pxc worker"
	Purpose string     `json:"purpose"` // worker | cron | watch | server | runtime | other
	Object  string     `json:"object,omitempty"`
	Count   int        `json:"count"` // goroutines with this very stack
	IDs     []int64    `json:"ids,omitempty"`
	Wait    opdWait    `json:"wait"`
	SinceMs int64      `json:"sinceMs"` // how long it waits, -1 unknown
	Tone    string     `json:"tone"`    // ok | quiet | warn | danger
	Frames  []opdFrame `json:"frames"`
	Created string     `json:"created,omitempty"`
	Stuck   bool       `json:"stuck,omitempty"` // same frame and wait in the snapshot it is compared with

	Doing     string `json:"doing,omitempty"`     // "reconcileUsers, IsOldPassDiscarded"
	SinceHow  string `json:"sinceHow,omitempty"`  // "" exact | least: it waits at least SinceMs | most: at most
	PassMs    int64  `json:"passMs,omitempty"`    // worker: how long this pass has run
	PassStart int64  `json:"passStart,omitempty"` // worker: when this pass began, on the operator's own clock (unix ms)
}

type opdWait struct {
	Kind   string `json:"kind"` // running | io | exec | mutex | chan | sleep | select | cond | syscall | idle | gc
	Text   string `json:"text"` // "an answer from MySQL on cluster1-pxc-1 (10.42.1.14:33062)"
	Peer   string `json:"peer,omitempty"`
	Pod    string `json:"pod,omitempty"`
	Holder int64  `json:"holder,omitempty"`
	Lock   string `json:"lock,omitempty"`   // "lock for cluster1 (statusMutex)"
	Detail string `json:"detail,omitempty"` // the statement, command or request, masked
	Until  int64  `json:"until,omitempty"`  // unix ms: when a sleep ends, or when it gives up waiting
}

type opdWaitEdge struct {
	From int64  `json:"from"` // goroutine
	To   string `json:"to"`   // "g:<id>" | "peer:<addr>" | "lock:<addr>"
	Text string `json:"text"`
}

type opdSnapshot struct {
	ID       string        `json:"id"`
	At       int64         `json:"at"`
	PausedUS int64         `json:"pausedUs"`
	Total    int           `json:"total"`
	Verdict  string        `json:"verdict"`
	Tone     string        `json:"tone"`
	Groups   []opdGoGroup  `json:"groups"`
	Edges    []opdWaitEdge `json:"edges"`
	Next     []opdNext     `json:"next"`
	Than     string        `json:"than,omitempty"` // the snapshot Stuck is against
	Why      string        `json:"why,omitempty"`  // taken by itself: why
	By       string        `json:"by,omitempty"`
	Kept     bool          `json:"kept,omitempty"`
}

type opdGoGroup struct {
	Purpose string  `json:"purpose"`
	Label   string  `json:"label"`
	Folded  bool    `json:"folded,omitempty"`
	Total   int     `json:"total"`
	Rows    []opdGo `json:"rows"`
}

type opdNext struct {
	ID    string `json:"id"` // packets | states | core | stop-on-return | log | kubectl
	Label string `json:"label"`
	Text  string `json:"text,omitempty"`
	Arg   string `json:"arg,omitempty"` // pod ns/name, function, command
	G     int64  `json:"g,omitempty"`   // the goroutine it is about
}

// ---------------------------------------------------------------- what the parts give each other

// opdHit is one marker reached, as the run loop hands it to the tracer while the operator is paused.
// eval reads more in the hit's scope before it runs on: every call costs pause time.
type opdHit struct {
	Marker *opdMarker
	Thread *dlvThread
	At     time.Time
	G      int64
	Eval   func(expr string, cfg dlvLoadConfig) (dlvVariable, error)
	Stack  func(depth int) ([]dlvStackframe, error)
	Args   func(cfg dlvLoadConfig) ([]dlvVariable, error) // results have flag 16; Eval cannot name ~r0
}

// opdTracer gathers passes from trace hits. The session calls it from one goroutine.
type opdTracer interface {
	Hit(ctx context.Context, h opdHit)
	// Paused adds what one hit cost, so that it can be taken out of the times.
	Paused(g int64, d time.Duration)
	// StopInPass marks the pass a stop happened in; its times are not real.
	StopInPass(g int64)
	// PassOf is the pass the goroutine is in, nil when none was seen to start.
	PassOf(g int64) *opdPass
	// LastOf is the pass the goroutine is in or has just ended: at its return a pass is over already.
	LastOf(g int64) *opdPass
	// SinceStop returns the calls recorded after the mark, and moves the mark.
	SinceStop() []opdCall
	Markers(groups map[string]bool, steps []opdStep) []opdMarker
	// CallMarkers are the places where one group's calls are made; asking changes nothing.
	CallMarkers(group string) []opdMarker
	// Stood takes a stop's length out of the times.
	Stood(d time.Duration)
	List() []*opdPass
	Get(id string) *opdPass
	Clear()
	// Cut ends the passes under way: their markers are being changed.
	Cut()
}
