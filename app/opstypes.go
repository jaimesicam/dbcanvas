package main

import "encoding/json"

// opstypes.go: what Operator Summary says about one capture. Shared by every part (ops*.go); the page
// and `dbcanvas opsummary --json` read exactly this.

// opsCite is one claim and where it was read: a file of the archive, a line, and the text around it.
type opsCite struct {
	Claim   string    `json:"claim"` // a sentence: what this line says
	File    string    `json:"file,omitempty"`
	Line    int       `json:"line,omitempty"` // 1-based; 0: the file as a whole
	Excerpt []opsLine `json:"excerpt,omitempty"`
	Obj     *opsRef   `json:"obj,omitempty"` // the object it belongs to
	Path    string    `json:"path,omitempty"`
	At      int64     `json:"at,omitempty"` // when it happened, ms; 0 unknown
}

type opsLine struct {
	N    int    `json:"n"`
	Text string `json:"t"`              // masked
	Mark string `json:"mark,omitempty"` // the part of Text the claim was read from
}

// opsRef names an object of the capture.
type opsRef struct {
	Kind      string `json:"kind"`
	NS        string `json:"ns,omitempty"`
	Name      string `json:"name"`
	UID       string `json:"uid,omitempty"`
	Container string `json:"container,omitempty"`
}

// Trust: how a step is known.
const (
	opsRecorded = "recorded" // written in the capture, or joined by ownership or use
	opsInferred = "inferred" // follows from recorded facts by a named rule
	opsMissing  = "missing"  // would settle it, and is not in the capture
)

// Step roles.
const (
	opsCause       = "cause"
	opsConsequence = "consequence"
	opsRisk        = "risk" // what happens next
)

type opsStep struct {
	Role     string    `json:"role"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail,omitempty"`
	Trust    string    `json:"trust"`
	Rule     string    `json:"rule,omitempty"` // the rule that joined it, when inferred
	Evidence []opsCite `json:"evidence,omitempty"`
	Obj      *opsRef   `json:"obj,omitempty"`
	At       int64     `json:"at,omitempty"` // ms
}

type opsAlternative struct {
	What string `json:"what"` // another reading that fits the same facts
	Why  string `json:"why"`  // what would rule it out
	Cmd  string `json:"cmd,omitempty"`
}

type opsNext struct {
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
	Cmd   string `json:"cmd,omitempty"` // filled in with the capture's own names
	Doc   string `json:"doc,omitempty"` // a link to the operator's documentation
}

type opsAsk struct {
	What string `json:"what"`           // what is missing
	Why  string `json:"why,omitempty"`  // because: why it is not in the capture
	Cost string `json:"cost,omitempty"` // what the reading loses without it
	Cmd  string `json:"cmd,omitempty"`
	Get  string `json:"get,omitempty"` // how to get it in words, beside the command or where there is none
}

// Stakes, in the order problems are ranked within "still happening".
const (
	opsStakeData       = "data at risk"
	opsStakeDown       = "service down"
	opsStakeRedundancy = "redundancy lost"
	opsStakeDeadline   = "a deadline"
	opsStakeHygiene    = "hygiene"
)

// opsProblem is one cause with its consequences.
type opsProblem struct {
	ID       string           `json:"id"`  // stable within a capture: also the page's address
	Sig      string           `json:"sig"` // the same problem in another capture: rule + object kind and role, no generated names
	Rule     string           `json:"rule"`
	Severity string           `json:"severity"` // critical | warning | note
	Title    string           `json:"title"`
	Detail   string           `json:"detail,omitempty"` // one or two sentences
	Clause   string           `json:"clause,omitempty"` // for the account: "cluster1-pxc-1 has been killed for memory 14 times since 13:12"
	Rank     string           `json:"rank,omitempty"`   // why it has this rank, in a clause
	Stake    string           `json:"stake"`
	Since    int64            `json:"since,omitempty"` // ms
	SinceHow string           `json:"sinceHow,omitempty"`
	Now      bool             `json:"now"`               // still happening at the capture
	Cluster  string           `json:"cluster,omitempty"` // opsCluster.ID
	Obj      *opsRef          `json:"obj,omitempty"`     // what it is about
	Objs     []opsRef         `json:"objs,omitempty"`    // every object it touches
	Steps    []opsStep        `json:"steps"`
	Explains []string         `json:"explains,omitempty"` // ids of the findings it absorbs
	Alts     []opsAlternative `json:"alternatives,omitempty"`
	Next     []opsNext        `json:"next,omitempty"`
	Ask      []opsAsk         `json:"ask,omitempty"`
	SeenIn   []opsSeen        `json:"seenIn,omitempty"`
	Known    []opsKnown       `json:"known,omitempty"`
	MakeIt   string           `json:"makeIt,omitempty"` // id of the scenario that makes it happen on a copy
	Aside    *opsMark         `json:"aside,omitempty"`  // marked as expected
	Test     *opsTest         `json:"test,omitempty"`   // how to ask a live cluster whether it is still so

	held    int  // how many pods of the database it keeps down
	backups bool // what is at risk is only that no backup is made (opsStakeOrder)
}

// opsTest is a question a live cluster can answer with one read-only look. The parts that know a rule
// fill Kind and Args; opsstill.go runs it and writes it as a script.
type opsTest struct {
	Kind string            `json:"kind"`
	Args map[string]string `json:"args,omitempty"`
}

type opsSeen struct {
	Dump int64  `json:"dump"`
	Name string `json:"name"`
	At   string `json:"at"`
	Prob string `json:"problem,omitempty"` // its id there
	Same bool   `json:"same,omitempty"`    // a capture of the same cluster
}

// opsKnown is a match on a signature, never a diagnosis.
type opsKnown struct {
	Key     string `json:"key"` // the upstream issue
	URL     string `json:"url,omitempty"`
	Title   string `json:"title"`
	Fixed   string `json:"fixed,omitempty"` // the release that has the fix
	Checked string `json:"checked"`         // when the entry was added, and on what versions
	Match   string `json:"match,omitempty"` // what matched, in a sentence that says it is no diagnosis
}

// opsMark is a problem somebody set aside.
type opsMark struct {
	Sig    string `json:"sig"`
	Reason string `json:"reason"`
	By     string `json:"by"`
	At     string `json:"at"`
}

// opsFinding is one symptom, as opFinding, with an id, its evidence and its object.
type opsFinding struct {
	ID       string    `json:"id"`
	Severity string    `json:"severity"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail,omitempty"`
	Obj      *opsRef   `json:"obj,omitempty"`
	Cluster  string    `json:"cluster,omitempty"`
	Group    string    `json:"group,omitempty"` // node | workload | pod | cr | operator | backup | cert | storage | galera | schedule | budget | rollout | db | log | lint | collector
	Evidence []opsCite `json:"evidence,omitempty"`
	At       int64     `json:"at,omitempty"`

	key  string   // what about the object
	comp string   // cr: the component that is short: pxc, rs0
	live bool     // operator: it still fails on it at the capture
	pods []string // log: the pods whose logs say it, by uid
}

// opsCluster is a database cluster of the capture: a root custom resource, or a namespace with none.
type opsCluster struct {
	ID      string  `json:"id"`               // "<ns>/<kind>/<name>", or "<ns>" for a namespace with no custom resource
	Label   string  `json:"label"`            // "pxc/cluster1"
	Engine  string  `json:"engine,omitempty"` // pxc | ps | psmdb | pg | pgo | cnpg | everest
	Obj     *opsRef `json:"obj,omitempty"`
	NS      string  `json:"ns"`
	State   string  `json:"state,omitempty"`
	Version string  `json:"version,omitempty"` // the operator's
	DB      string  `json:"db,omitempty"`      // the database image's tag

	// OpenEverest: the operator's own resource beneath the DatabaseCluster. The two are one cluster; what
	// belongs to either belongs to this one.
	Under        *opsRef `json:"under,omitempty"`
	UnderEngine  string  `json:"underEngine,omitempty"`  // pxc | psmdb | pg
	UnderVersion string  `json:"underVersion,omitempty"` // that operator's
}

// opsTile is one of the seven checks.
type opsTile struct {
	Key   string `json:"key"` // nodes workloads pods database backups certificates operator
	Label string `json:"label"`
	Tone  string `json:"tone"`  // good | warn | bad | none (not in the capture)
	Value string `json:"value"` // a state in words, never a count alone
	Hint  string `json:"hint,omitempty"`
	Tab   string `json:"tab,omitempty"` // where it leads
}

type opsCoverage struct {
	Files     int      `json:"files"` // in the archive
	Read      int      `json:"read"`  // read by this page
	Bytes     int64    `json:"bytes"`
	Line      string   `json:"line"`      // "214 files read · 3 pods without logs · no nodes"
	Collector string   `json:"collector"` // which collector, and its layout
	Notes     []string `json:"notes,omitempty"`
	Errors    []opsAsk `json:"errors,omitempty"`  // the collector's own errors, each with what it cost
	Sampled   []string `json:"sampled,omitempty"` // logs of which only both ends were read
}

// opsText is a sentence with links in it: the account's.
type opsText struct {
	T    string `json:"t"`
	Prob string `json:"problem,omitempty"` // this piece leads to a problem
	Bold bool   `json:"bold,omitempty"`
}

type opsAccount struct {
	Headline string    `json:"headline"` // "Percona Operator for MySQL (PXC) 1.20.0 · PXC 8.4.11 · Kubernetes 1.34"
	Pieces   []opsText `json:"pieces"`
	Plain    string    `json:"plain"` // the same as one string
	Read     string    `json:"read"`  // "Read from 214 files. 9 of 11 findings are explained by the three problems below."
	Healthy  bool      `json:"healthy"`
	Aside    string    `json:"aside,omitempty"` // "1 problem set aside by Jaime"
}

// opsFold is something that is fine, or expected, said in one line.
type opsFold struct {
	Key   string   `json:"key"` // healthy | startup | unexplained | lint | aside
	Label string   `json:"label"`
	Text  string   `json:"text"`
	IDs   []string `json:"ids,omitempty"` // findings or problems folded in
	Lines []string `json:"lines,omitempty"`
}

// opsNodeCol is one column of "Where everything runs".
type opsNodeCol struct {
	Name     string       `json:"name"` // "" for pods without a node
	Obj      *opsRef      `json:"obj,omitempty"`
	Ready    bool         `json:"ready"`
	Note     string       `json:"note,omitempty"`   // cordoned, under pressure
	MemHas   int64        `json:"memHas,omitempty"` // allocatable, bytes
	MemAsk   int64        `json:"memAsk,omitempty"` // requests
	MemLimit int64        `json:"memLimit,omitempty"`
	CPUHas   int64        `json:"cpuHas,omitempty"` // millicores
	CPUAsk   int64        `json:"cpuAsk,omitempty"`
	CPULimit int64        `json:"cpuLimit,omitempty"`
	Pods     []opsNodePod `json:"pods"`

	State   string `json:"state,omitempty"`   // Ready | Cordoned | Not ready | Not in the capture | No node
	Tone    string `json:"tone,omitempty"`    // good | warn | bad | none
	Short   string `json:"short,omitempty"`   // the name without what every node's begins with
	NoLimit int    `json:"noLimit,omitempty"` // running pods with no memory limit: memLimit is without them
	Others  int    `json:"others,omitempty"`  // pods of clusters that are not picked: counted in the sums, not in pods
	Machine bool   `json:"machine,omitempty"` // a K3D node: it reports the whole machine, which it shares
}

type opsNodePod struct {
	Obj    opsRef `json:"obj"`
	Tone   string `json:"tone"` // good | warn | bad | done
	State  string `json:"state"`
	Role   string `json:"role,omitempty"` // primary, writer (PXC), replica, member, proxy, operator, backup, restore
	System bool   `json:"system,omitempty"`
	Part   string `json:"part,omitempty"` // the workload it belongs to

	Why      string `json:"why,omitempty"` // no node: what keeps it out
	MemAsk   int64  `json:"memAsk,omitempty"`
	MemLimit int64  `json:"memLimit,omitempty"`
	CPUAsk   int64  `json:"cpuAsk,omitempty"`
	CPULimit int64  `json:"cpuLimit,omitempty"`
}

// opsReport is the Overview: GET /api/opsummary/read.
type opsReport struct {
	Src        string         `json:"src"`
	Dump       *k8sDump       `json:"dump,omitempty"`
	Name       string         `json:"name"`
	CapturedAt int64          `json:"capturedAt"` // ms
	Clusters   []opsCluster   `json:"clusters"`
	Cluster    string         `json:"cluster"` // the picked one's id, or "all"
	Account    opsAccount     `json:"account"`
	Tiles      []opsTile      `json:"tiles"`
	Problems   []*opsProblem  `json:"problems"`
	Findings   []*opsFinding  `json:"findings"` // every one; those a problem explains are named in it
	Folds      []opsFold      `json:"folds"`
	Nodes      []opsNodeCol   `json:"nodes"`
	NodesNote  string         `json:"nodesNote,omitempty"`
	DB         *opsDBView     `json:"db,omitempty"` // the short form, as on the Database tab
	Missing    []opsAsk       `json:"missing"`
	Coverage   opsCoverage    `json:"coverage"`
	Aside      []opsMark      `json:"aside,omitempty"`
	HasLogs    bool           `json:"hasLogs"` // there are logs that Log Summary can read: GET /api/opsummary/logs
	Counts     map[string]int `json:"counts"`  // per tab, for its label: objects, lint, certs, …
}

// ---------------------------------------------------------------- the tabs

// opsDBView is what the database says about itself: one per cluster.
type opsDBView struct {
	Cluster string       `json:"cluster"`
	Engine  string       `json:"engine"`
	Title   string       `json:"title"`
	Lead    string       `json:"lead"` // one sentence: who serves, who leads
	Members []opsMember  `json:"members"`
	Groups  []opsDBGroup `json:"groups,omitempty"` // shards, replica sets, sources
	Facts   []opsFact    `json:"facts,omitempty"`
	Joins   []opsJoin    `json:"joins,omitempty"`  // Kubernetes' view beside the database's
	Checks  []opsFact    `json:"checks,omitempty"` // the rules behind Joins: what each compared, or why it could not
	Recover *opsRecovery `json:"recover,omitempty"`
	Tone    string       `json:"tone"` // good | warn | bad | none
	Note    string       `json:"note,omitempty"`
	Links   []opsFact    `json:"links,omitempty"`
}

type opsMember struct {
	Obj     *opsRef   `json:"obj,omitempty"`
	Name    string    `json:"name"`
	Role    string    `json:"role,omitempty"` // primary, replica, arbiter, mongos …
	State   string    `json:"state"`          // the database's word: Synced, SECONDARY, streaming
	Tone    string    `json:"tone"`
	Pod     string    `json:"pod,omitempty"` // Kubernetes' word: Running, ready
	Version string    `json:"version,omitempty"`
	Pos     string    `json:"pos,omitempty"` // seqno, GTID set, optime, LSN
	Lag     string    `json:"lag,omitempty"`
	Group   string    `json:"group,omitempty"` // replica set or shard
	Cells   []opsFact `json:"cells,omitempty"` // per engine: safe to bootstrap, timeline …
	How     string    `json:"how"`             // where the state was read, in words
	Cites   []opsCite `json:"cites,omitempty"`
	At      int64     `json:"at,omitempty"`
}

type opsDBGroup struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Tone string `json:"tone"`
	Text string `json:"text"`
}

type opsFact struct {
	Label string   `json:"label"`
	Value string   `json:"value"`
	Tone  string   `json:"tone,omitempty"`
	Hint  string   `json:"hint,omitempty"`
	Cite  *opsCite `json:"cite,omitempty"`
}

// opsJoin is one row of "two views read together".
type opsJoin struct {
	Rule    string    `json:"rule"`
	Obj     *opsRef   `json:"obj,omitempty"`
	K8s     string    `json:"k8s"`
	DB      string    `json:"db"`
	Reading string    `json:"reading"`
	Tone    string    `json:"tone"`
	Cites   []opsCite `json:"cites"`
}

// opsRecovery is what to do when no member serves.
type opsRecovery struct {
	Needed bool      `json:"needed"`
	From   string    `json:"from,omitempty"` // the member to start from
	Why    string    `json:"why"`
	Steps  []opsNext `json:"steps"`
}

type opsMoment struct {
	At    int64    `json:"at"`
	End   int64    `json:"end,omitempty"`
	Lane  string   `json:"lane"`
	Kind  string   `json:"kind"` // created | condition | start | exit | event | backup | rollout | log | state
	Tone  string   `json:"tone"` // good | warn | bad | change | none
	Text  string   `json:"text"`
	Who   string   `json:"who"`
	Trust string   `json:"trust"`
	Count int      `json:"count,omitempty"`
	Obj   *opsRef  `json:"obj,omitempty"`
	Cite  *opsCite `json:"cite,omitempty"`
	Prob  string   `json:"problem,omitempty"`
	N     int      `json:"n"`               // index, for the address
	From  string   `json:"from,omitempty"`  // what kind of record: object, condition, container, event, database log …
	Going bool     `json:"going,omitempty"` // around a moment: it repeated before and after, not then

	Then int64 `json:"then,omitempty"` // around a moment: its record nearest to it, when that is not the first

	cluster string
	hits    []opsTimeHit // the lines behind a run of one log message
}

type opsLane struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Group string   `json:"group"` // resource, configuration, pods, database, operator, events
	Obj   *opsRef  `json:"obj,omitempty"`
	Bars  []opsBar `json:"bars,omitempty"`

	Sub     string `json:"sub,omitempty"` // under the label: "pod · node-a"
	Cluster string `json:"cluster,omitempty"`
}

type opsBar struct {
	From int64  `json:"from"`
	To   int64  `json:"to"`
	Tone string `json:"tone"` // good | warn | bad | change | none (not recorded)
	Text string `json:"text"`
}

type opsTimeline struct {
	From, To  int64       `json:"-"`
	Start     int64       `json:"start"`
	End       int64       `json:"end"` // the capture
	Windows   []opsWindow `json:"windows"`
	Thin      string      `json:"thin,omitempty"` // where the record thins out, in words
	ThinAt    int64       `json:"thinAt,omitempty"`
	Lanes     []opsLane   `json:"lanes"`
	Moments   []opsMoment `json:"moments"`
	Order     []opsMoment `json:"order,omitempty"` // what the order shows: first change before the first failure
	OrderSay  string      `json:"orderSay,omitempty"`
	OrderProb string      `json:"orderProblem,omitempty"`
	Left      int         `json:"left,omitempty"` // moments not sent

	Window     string      `json:"window,omitempty"`     // the window's id; "" for a stretch zoomed to
	At         int64       `json:"at,omitempty"`         // the selected moment
	Around     []opsMoment `json:"around"`               // every record within 30 s of it, with its lines
	AroundLeft int         `json:"aroundLeft,omitempty"` // records not sent
}

type opsWindow struct {
	ID    string `json:"id"` // 1h | 24h | 7d | all
	Label string `json:"label"`
	From  int64  `json:"from"`
	N     int    `json:"n"`
}

// opsLint is one judged setting.
type opsLint struct {
	ID       string   `json:"id"`       // upgrade-auto, no-limits …
	Severity string   `json:"severity"` // note, unless a problem uses it
	Title    string   `json:"title"`
	Detail   string   `json:"detail,omitempty"`
	Field    string   `json:"field,omitempty"` // spec.upgradeOptions.apply
	Value    string   `json:"value,omitempty"`
	Better   string   `json:"better,omitempty"`
	Doc      string   `json:"doc,omitempty"`
	Cluster  string   `json:"cluster,omitempty"`
	Obj      *opsRef  `json:"obj,omitempty"`
	Cite     *opsCite `json:"cite,omitempty"`
	Prob     string   `json:"problem,omitempty"`
}

// opsJSON is a tab's own shape where nobody else reads it.
type opsJSON = json.RawMessage
