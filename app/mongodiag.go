package main

// MongoDB diagnosis: several processes' diagnostic data and logs, read as one thing.
//
// A capture is one process. An incident is not: a member that died shows in its own
// capture as samples that stop and in the others' as a member that went unreachable, an
// election is seen by every member that voted, and sixteen processes on one host all
// report that host's memory. Read one at a time those are sixteen pages each with its own
// findings; this file reads them together, so that an election is one event with its
// witnesses, a host is judged once, and "psmrs02 unreachable" is joined to what psmrs02's
// own capture says happened to it.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// mdNode is one process in a workspace.
type mdNode struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Host    string `json:"host,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Role    string `json:"role,omitempty"`
	ReplSet string `json:"replSet,omitempty"`
	Version string `json:"version,omitempty"`
	StackID int64  `json:"stackId,omitempty"`
	NodeID  string `json:"nodeId,omitempty"`
	// Capture is the id of its diagnostic data in the store; empty when only a log came.
	Capture string `json:"capture,omitempty"`
	// LogSrc is its source in the workspace's log bundle, or -1.
	LogSrc  int        `json:"logSrc"`
	LogFile string     `json:"logFile,omitempty"`
	Anatomy *fdAnatomy `json:"anatomy,omitempty"`
	Err     string     `json:"err,omitempty"`
	// HostGroup is shared by processes that ran on the same machine.
	HostGroup int `json:"hostGroup"`
}

// mdWorkspace is a set of processes read together.
type mdWorkspace struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Source    string   `json:"source"` // stack | upload
	Owner     int64    `json:"owner"`
	Created   string   `json:"created"`
	StackID   int64    `json:"stackId,omitempty"`
	StackName string   `json:"stackName,omitempty"`
	Nodes     []mdNode `json:"nodes"`
	LogBundle string   `json:"logBundle,omitempty"`
	From      float64  `json:"from"`
	To        float64  `json:"to"`
	Notes     []string `json:"notes,omitempty"`
	// Marks are what the person noted: see mongomarks.go.
	Marks []mdMark `json:"marks,omitempty"`

	mu       sync.Mutex
	readings map[string]*mdReading
	stmts    map[string][]msNode
	// bound is set once the nodes share their captures' own anatomy: see bind.
	bound bool
}

var mdSpaces = struct {
	sync.Mutex
	m map[string]*mdWorkspace
}{m: map[string]*mdWorkspace{}}

func mdDir() (string, error) {
	base, err := dataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "mongodiag"), nil
}

func (ws *mdWorkspace) save() {
	dir, err := mdDir()
	if err != nil {
		return
	}
	d := filepath.Join(dir, ws.ID)
	if os.MkdirAll(d, 0o700) != nil {
		return
	}
	if b, err := json.Marshal(ws); err == nil {
		os.WriteFile(filepath.Join(d, "workspace.json"), b, 0o600)
	}
}

func mdGet(id string) *mdWorkspace {
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return nil
	}
	mdSpaces.Lock()
	ws := mdSpaces.m[id]
	mdSpaces.Unlock()
	if ws != nil {
		return ws
	}
	dir, err := mdDir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, id, "workspace.json"))
	if err != nil {
		return nil
	}
	ws = &mdWorkspace{}
	if json.Unmarshal(b, ws) != nil {
		return nil
	}
	mdSpaces.Lock()
	if have := mdSpaces.m[id]; have != nil {
		ws = have
	} else {
		mdSpaces.m[id] = ws
	}
	mdSpaces.Unlock()
	return ws
}

func mdRemember(ws *mdWorkspace) {
	mdSpaces.Lock()
	mdSpaces.m[ws.ID] = ws
	mdSpaces.Unlock()
	ws.save()
}

// capture opens a node's capture.
func (n *mdNode) capture() (*fsCapture, error) {
	if n.Capture == "" {
		return nil, fmt.Errorf("%s has no diagnostic data in this workspace", n.Label)
	}
	st, err := ftdcStore()
	if err != nil {
		return nil, err
	}
	return st.get(n.Capture)
}

func (ws *mdWorkspace) node(key string) *mdNode {
	for i := range ws.Nodes {
		if ws.Nodes[i].Key == key {
			return &ws.Nodes[i]
		}
	}
	return nil
}

// mdInput is what one process contributed before it is stored.
type mdInput struct {
	Label   string
	StackID int64
	NodeID  string
	Files   []ftdcNamed
	Log     []byte
	LogName string
	// Profile is exported system.profile documents, Extended JSON, one a line.
	Profile [][]byte
	Err     string
}

// mdBuild stores the inputs and assembles the workspace.
func mdBuild(label, source string, owner int64, stackID int64, stackName string, ins []mdInput) (*mdWorkspace, error) {
	st, err := ftdcStore()
	if err != nil {
		return nil, err
	}
	ws := &mdWorkspace{ID: fmt.Sprintf("md%d", time.Now().UnixNano()), Label: label, Source: source, Owner: owner,
		Created: time.Now().UTC().Format(time.RFC3339), StackID: stackID, StackName: stackName}
	type built struct {
		node mdNode
		log  []byte
		name string
		prof [][]byte
	}
	out := make([]built, len(ins))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range ins {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			in := ins[i]
			n := mdNode{Key: "n" + strconv.Itoa(i), Label: in.Label, StackID: in.StackID, NodeID: in.NodeID, LogSrc: -1, Err: in.Err}
			if len(in.Files) > 0 {
				c, err := st.put(in.Files, in.Label, source)
				if err != nil {
					if n.Err == "" {
						n.Err = err.Error()
					}
				} else {
					a := c.anatomy()
					n.Capture, n.Anatomy = c.ID, a
					n.Host, n.Kind, n.Role, n.ReplSet, n.Version = a.Host, a.Kind, a.Role, a.ReplSet, a.Version
					// The name the process gives itself is the one its peers and its log
					// use for it.
					if a.Host != "" {
						n.Label = a.Host
					}
				}
			}
			if n.Label == "" {
				n.Label = "process " + strconv.Itoa(i+1)
			}
			out[i] = built{node: n, log: in.Log, name: in.LogName, prof: in.Profile}
		}(i)
	}
	wg.Wait()
	var logs []lsInput
	usableExtra := 0
	for i := range out {
		n := out[i].node
		if len(out[i].log) > 0 {
			n.LogSrc = len(logs)
			n.LogFile = out[i].name
			logs = append(logs, lsInput{Name: n.Label, Path: out[i].name, Origin: "node", Engine: pktEngineMongoDB,
				Data: out[i].log, ReadAt: float64(time.Now().Unix())})
		}
		if n.Capture == "" && n.LogSrc < 0 && len(out[i].prof) == 0 {
			if n.Err == "" {
				n.Err = "nothing readable was found for this process"
			}
		}
		if len(out[i].prof) > 0 {
			ws.saveProfile(n.Key, out[i].prof, true)
			usableExtra++
		}
		ws.Nodes = append(ws.Nodes, n)
	}
	sort.SliceStable(ws.Nodes, func(i, j int) bool { return mdNodeLess(ws.Nodes[i], ws.Nodes[j]) })
	usable := usableExtra
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if a := n.Anatomy; a != nil {
			usable++
			if ws.From == 0 || a.From < ws.From {
				ws.From = a.From
			}
			if a.To > ws.To {
				ws.To = a.To
			}
		}
	}
	if len(logs) > 0 {
		origin := "upload"
		if source == "stack" {
			origin = "node"
		}
		rec := lsNewBundle(label, origin, stackID, stackName, logs)
		ws.LogBundle = rec.ID
		usable++
		// A log handed over with a capture may not be its log: one from another member
		// in the same folder, or an old file. What the log says of its process is set
		// against what the capture says.
		for i := range ws.Nodes {
			n := &ws.Nodes[i]
			if n.LogSrc < 0 || n.Capture == "" {
				continue
			}
			c, err := n.capture()
			if err != nil {
				continue
			}
			a := c.anatomy()
			note, refuse := mlCheckLog(n.Label, c.Meta, a.From, a.To, logs[n.LogSrc].Data)
			if note != "" {
				ws.Notes = append(ws.Notes, note)
			}
			if refuse {
				n.LogSrc = -1
			}
		}
		// Kept on disk too: the bundle itself lives in memory and a restart loses it.
		if dir, err := mdDir(); err == nil {
			d := filepath.Join(dir, ws.ID, "logs")
			if os.MkdirAll(d, 0o700) == nil {
				for i := range ws.Nodes {
					if n := &ws.Nodes[i]; n.LogSrc >= 0 {
						os.WriteFile(filepath.Join(d, n.Key+".log"), logs[n.LogSrc].Data, 0o600)
					}
				}
			}
		}
	}
	if usable == 0 {
		msg := "no diagnostic data or MongoDB log was found in that"
		for _, n := range ws.Nodes {
			if n.Err != "" {
				msg = n.Err
				break
			}
		}
		return nil, fmt.Errorf("%s", msg)
	}
	mdHostGroups(ws)
	mdNames(ws)
	mdRemember(ws)
	return ws, nil
}

func mdNodeLess(a, b mdNode) bool {
	rank := func(n mdNode) int {
		switch {
		case n.Kind == "mongos":
			return 0
		case n.Role == "config server":
			return 1
		}
		return 2
	}
	if ra, rb := rank(a), rank(b); ra != rb {
		return ra < rb
	}
	if a.ReplSet != b.ReplSet {
		return a.ReplSet < b.ReplSet
	}
	return a.Label < b.Label
}

// mdNames gives every member of a set the name the member itself reports. The metrics
// number the members and never name them; the one that knows it is member 2 is member 2.
func mdNames(ws *mdWorkspace) {
	names := map[string]map[int]string{}
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.Anatomy == nil || n.ReplSet == "" {
			continue
		}
		for _, m := range n.Anatomy.Members {
			if m.Self {
				if names[n.ReplSet] == nil {
					names[n.ReplSet] = map[int]string{}
				}
				names[n.ReplSet][m.ID] = n.Label
			}
		}
	}
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.Anatomy == nil {
			continue
		}
		for k := range n.Anatomy.Members {
			m := &n.Anatomy.Members[k]
			if name := names[n.ReplSet][m.ID]; name != "" {
				m.Name = name
			} else if m.Self {
				m.Name = n.Label
			}
		}
	}
}

// bind makes each node's anatomy the one its capture holds, and names the members on it.
// The rules read a capture's own anatomy; a workspace loaded from disk has a copy, and
// names written on the copy never reached the findings ("member 0 was unreachable").
func (ws *mdWorkspace) bind() {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.bound {
		return
	}
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.Capture == "" {
			continue
		}
		if c, err := n.capture(); err == nil {
			n.Anatomy = c.anatomy()
		}
	}
	mdNames(ws)
	ws.bound = true
}

// mdHostGroups finds the processes that share a machine: same memory size, and the same
// kernel counter read at the same moment. Host findings are then stated once per machine.
func mdHostGroups(ws *mdWorkspace) {
	// The kernel's boot time is the same for every process on a machine and, with the
	// memory size beside it, different on any other.
	type id struct{ boot, mem int64 }
	seen := map[id]int{}
	group := 0
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		n.HostGroup = -1
		c, err := n.capture()
		if err != nil {
			continue
		}
		bt, mt := c.metric("systemMetrics.cpu.btime"), c.metric("systemMetrics.memory.MemTotal_kb")
		if bt == nil || mt == nil || bt.Last == 0 {
			continue
		}
		k := id{bt.Last, mt.Last}
		g, ok := seen[k]
		if !ok {
			g = group
			seen[k] = g
			group++
		}
		n.HostGroup = g
	}
	for i := range ws.Nodes {
		if ws.Nodes[i].HostGroup < 0 {
			ws.Nodes[i].HostGroup = group
			group++
		}
	}
}

// ---------------------------------------------------------------------------------------
// Reading the workspace.

// mdReading is every process's findings and events, merged.
type mdReading struct {
	From     float64     `json:"from"`
	To       float64     `json:"to"`
	Account  []string    `json:"account"`
	Findings []fdFinding `json:"findings"`
	Events   []fdEvent   `json:"events"`
	// Nodes is each process's count of findings by level, and its workload.
	Nodes map[string]mdNodeReading `json:"nodes"`
	Quiet bool                     `json:"quiet"`
}

type mdNodeReading struct {
	Crit  int                `json:"crit"`
	Warn  int                `json:"warn"`
	Info  int                `json:"info"`
	Load  map[string]float64 `json:"load,omitempty"`
	Step  float64            `json:"step"`
	Quiet bool               `json:"quiet"`
	Err   string             `json:"err,omitempty"`
	// Headroom is how close each resource came to its limit in the window.
	Headroom []fdHead `json:"headroom,omitempty"`
}

func (ws *mdWorkspace) read(from, to float64) (*mdReading, error) {
	if from <= 0 || from < ws.From {
		from = ws.From
	}
	if to <= 0 || to > ws.To {
		to = ws.To
	}
	key := fmt.Sprintf("%.3f|%.3f", from, to)
	ws.mu.Lock()
	if r := ws.readings[key]; r != nil {
		ws.mu.Unlock()
		return r, nil
	}
	ws.mu.Unlock()
	// A workspace read from disk, or one whose logs the process no longer holds, is put
	// back as it was built before it is read: the page that asks may have been open
	// since before DBCanvas restarted.
	ws.restoreLogs()
	ws.bind()
	per := make([]*fdReading, len(ws.Nodes))
	errs := make([]string, len(ws.Nodes))
	heads := make([][]fdHead, len(ws.Nodes))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range ws.Nodes {
		if ws.Nodes[i].Capture == "" {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c, err := ws.Nodes[i].capture()
			if err != nil {
				errs[i] = err.Error()
				return
			}
			a := c.anatomy()
			if to < a.From || from > a.To {
				return
			}
			rd, err := c.read(from, to, ws.Nodes[i].Label)
			if err != nil {
				errs[i] = err.Error()
				return
			}
			per[i] = rd
			heads[i] = c.headroom(from, to)
		}(i)
	}
	wg.Wait()
	out := mdMerge(ws, per, from, to)
	for i, h := range heads {
		if len(h) > 0 {
			nr := out.Nodes[ws.Nodes[i].Key]
			nr.Headroom = h
			out.Nodes[ws.Nodes[i].Key] = nr
		}
	}
	for i, e := range errs {
		if e != "" {
			nr := out.Nodes[ws.Nodes[i].Key]
			nr.Err = e
			out.Nodes[ws.Nodes[i].Key] = nr
		}
	}
	ws.mu.Lock()
	if ws.readings == nil || len(ws.readings) > 24 {
		ws.readings = map[string]*mdReading{}
	}
	ws.readings[key] = out
	ws.mu.Unlock()
	return out, nil
}

func mdOverlap(a, b *fdFinding, slack float64) bool {
	return a.From <= b.To+slack && b.From <= a.To+slack
}

// mdMerge turns per-process readings into one: a host judged once, a set's events stated
// once with who saw them, and a member's absence joined to that member's own account.
func mdMerge(ws *mdWorkspace, per []*fdReading, from, to float64) *mdReading {
	out := &mdReading{From: from, To: to, Nodes: map[string]mdNodeReading{}, Findings: []fdFinding{}, Events: []fdEvent{}, Quiet: true}
	type item struct {
		f    fdFinding
		node int
		gone bool
	}
	var all []item
	labelNode := map[string]int{}
	for i, n := range ws.Nodes {
		labelNode[n.Label] = i
	}
	for i, rd := range per {
		if rd == nil {
			continue
		}
		key := ws.Nodes[i].Key
		nr := mdNodeReading{Load: rd.Load, Step: rd.Step, Quiet: rd.Quiet}
		for _, f := range rd.Findings {
			switch f.Level {
			case "crit":
				nr.Crit++
			case "warn":
				nr.Warn++
			default:
				nr.Info++
			}
			f.ID = key + ":" + f.ID
			if f.Cause != "" {
				f.Cause = key + ":" + f.Cause
			}
			for k := range f.Explains {
				f.Explains[k] = key + ":" + f.Explains[k]
			}
			if f.Scope == "set" && f.Subject == "" {
				f.Subject = ws.Nodes[i].ReplSet
			}
			all = append(all, item{f: f, node: i})
		}
		out.Nodes[key] = nr
		out.Events = append(out.Events, rd.Events...)
	}
	// Merge what several processes saw of one thing.
	redirect := map[string]string{}
	same := func(a, b *item) bool {
		if a.f.Rule != b.f.Rule || a.f.Scope != b.f.Scope {
			return false
		}
		na, nb := ws.Nodes[a.node], ws.Nodes[b.node]
		switch a.f.Scope {
		case "host":
			return na.HostGroup == nb.HostGroup && a.f.Subject == b.f.Subject && mdOverlap(&a.f, &b.f, 30)
		case "set", "cluster":
			if a.f.Scope == "set" && na.ReplSet != nb.ReplSet {
				return false
			}
			if a.f.Rule == "election" {
				return math.Abs(a.f.To-b.f.To) <= 20
			}
			return a.f.Subject == b.f.Subject && mdOverlap(&a.f, &b.f, 30)
		}
		return false
	}
	for i := range all {
		if all[i].gone {
			continue
		}
		a := &all[i]
		for j := i + 1; j < len(all); j++ {
			b := &all[j]
			if b.gone || a.node == b.node || !same(a, b) {
				continue
			}
			// Keep the fuller account: the member it happened to, else the longer span.
			keep, drop := a, b
			own := func(x *item) bool {
				return strings.HasPrefix(x.f.Title, "This member")
			}
			if (own(b) && !own(a)) || (!own(a) && !own(b) && b.f.To-b.f.From > a.f.To-a.f.From) {
				*a, *b = *b, *a
				keep, drop = a, b
			}
			keep.f.From, keep.f.To = math.Min(keep.f.From, drop.f.From), math.Max(keep.f.To, drop.f.To)
			if fdLevelRank(drop.f.Level) > fdLevelRank(keep.f.Level) {
				keep.f.Level = drop.f.Level
			}
			w := ws.Nodes[drop.node].Label
			seen := false
			for _, x := range keep.f.Witnesses {
				seen = seen || x == w
			}
			if !seen {
				keep.f.Witnesses = append(keep.f.Witnesses, w)
			}
			keep.f.Witnesses = append(keep.f.Witnesses, drop.f.Witnesses...)
			keep.f.Explains = append(keep.f.Explains, drop.f.Explains...)
			if keep.f.Cause == "" {
				keep.f.Cause = drop.f.Cause
			}
			redirect[drop.f.ID] = keep.f.ID
			drop.gone = true
		}
	}
	resolve := func(id string) string {
		for k := 0; k < 8; k++ {
			if to, ok := redirect[id]; ok {
				id = to
				continue
			}
			break
		}
		return id
	}
	var fs []fdFinding
	for i := range all {
		if all[i].gone {
			continue
		}
		f := all[i].f
		label := ws.Nodes[all[i].node].Label
		f.Node = label
		if strings.HasPrefix(f.Title, "This member") {
			f.Title = label + strings.TrimPrefix(f.Title, "This member")
		}
		if f.Scope == "host" && len(f.Witnesses) > 0 {
			f.Subject = "the host of " + label + " and " + strconv.Itoa(len(f.Witnesses)) + " more"
		}
		f.Cause = resolve(f.Cause)
		if f.Cause == f.ID {
			f.Cause = ""
		}
		fs = append(fs, f)
	}
	mdLogJoin(ws, fs)
	// Findings from statements alone, each under what explains it on the same process.
	for _, sf := range mdStatementFindings(ws, from, to, fs) {
		for j := range fs {
			g := &fs[j]
			if g.Node != sf.Node && !mlHas(g.Witnesses, sf.Node) {
				continue
			}
			if mlHas(fdGates[g.Rule], sf.Rule) && mdOverlap(&sf, g, 30) {
				sf.Cause = g.ID
				break
			}
		}
		fs = append(fs, sf)
	}
	var logEvents []fdEvent
	fs, logEvents = mlReplJoin(ws, fs, from, to)
	fs = mdDelayed(ws, fs)
	out.Events = append(out.Events, logEvents...)
	fs = append(fs, mdStopped(ws, from, to)...)
	fs = append(fs, mdOvercommit(ws, from, to)...)
	fs = append(fs, mdShardSkew(ws, from, to)...)
	fs = mdGroupSame(ws, fs)
	byID := map[string]*fdFinding{}
	for i := range fs {
		byID[fs[i].ID] = &fs[i]
	}
	// A host that ran out of memory under processes allowed more than it has: the
	// allowance is the cause, and it was there to be read before anything went wrong.
	hostOf := map[string]int{}
	for _, n := range ws.Nodes {
		hostOf[n.Label] = n.HostGroup
	}
	for i := range fs {
		if fs[i].Rule != "memory" || fs[i].Cause != "" {
			continue
		}
		for j := range fs {
			if fs[j].Rule == "overcommit" && hostOf[fs[j].Node] == hostOf[fs[i].Node] {
				fs[i].Cause = fs[j].ID
			}
		}
	}
	// A process killed from outside while its host was out of memory: the kernel's killer
	// chose it, and the shortage is the cause.
	for i := range fs {
		f := &fs[i]
		if (f.Rule != "stopped" && f.Rule != "restart") || f.Cause != "" || !strings.Contains(f.Title, " was killed ") {
			continue
		}
		for j := range fs {
			g := &fs[j]
			if g.Rule != "memory" || hostOf[g.Node] != hostOf[f.Node] || g.From > f.From+5 || g.To < f.From-60 {
				continue
			}
			f.Cause = g.ID
			if k := strings.Index(f.Detail, " When the host still had memory,"); k >= 0 {
				f.Detail = f.Detail[:k]
			}
			f.Detail += " The host had run out of memory from " + fgClock(g.From) + ": the kernel's out-of-memory killer chose it (dmesg on the host names it: \"Out of memory: Killed process\", or \"Memory cgroup out of memory\" when a container's limit was reached first)."
			break
		}
	}
	// A member that others lost, joined to what its own capture says happened to it.
	for i := range fs {
		f := &fs[i]
		if f.Rule != "member-down" {
			continue
		}
		ni, ok := labelNode[f.Subject]
		if !ok {
			continue
		}
		// A restart explains an absence better than a stall does, so it is looked for first.
		for _, rule := range []string{"restart", "stopped", "stall"} {
			found := false
			for j := range fs {
				g := &fs[j]
				mine := g.Node == ws.Nodes[ni].Label
				for _, w := range g.Witnesses {
					mine = mine || (g.Rule == "stall" && w == ws.Nodes[ni].Label)
				}
				if !mine || g.Rule != rule || !mdOverlap(f, g, 60) {
					continue
				}
				f.Cause = g.ID
				switch rule {
				case "restart":
					f.Detail = strings.TrimSpace(f.Detail + " " + f.Subject + "'s own capture has no samples for that stretch and then a new process: it was down, not cut off.")
				case "stopped":
					f.Detail = strings.TrimSpace(f.Detail + " " + f.Subject + "'s own capture ends there: it was down, not cut off.")
				}
				found = true
				break
			}
			if found {
				break
			}
		}
	}
	// An election that follows a member becoming unreachable is that member's loss.
	for i := range fs {
		f := &fs[i]
		if f.Rule != "election" || (f.Cause != "" && byID[f.Cause] != nil && byID[f.Cause].Rule != "memory") {
			continue
		}
		for j := range fs {
			g := &fs[j]
			if g.Rule == "member-down" && f.To >= g.From-5 && f.From <= g.To+30 && g.Cause != f.ID {
				f.Cause = g.ID
				break
			}
		}
	}
	// What a host-wide finding explains on each of its processes: nine journals slow at
	// once is the storage they share, and one member's slow writes over the same seconds
	// belong under it.
	overlaps := func(a, b *fdFinding) bool {
		lo, hi := math.Max(a.From, b.From), math.Min(a.To, b.To)
		return hi-lo >= 0.3*math.Min(a.To-a.From, b.To-b.From) && hi > lo
	}
	explains := func(cause, rule string) bool {
		for _, r := range fdGates[cause] {
			if r == rule {
				return true
			}
		}
		return false
	}
	for i := range fs {
		h := &fs[i]
		if h.Scope != "host" || h.Level == "info" || h.Rule == "overcommit" {
			continue
		}
		for j := range fs {
			f := &fs[j]
			if i == j || f.Cause != "" || f.Scope == "host" || hostOf[f.Node] != hostOf[h.Node] {
				continue
			}
			if explains(h.Rule, f.Rule) && overlaps(h, f) && h.Cause != f.ID {
				f.Cause = h.ID
			}
		}
	}
	// A router has no data of its own: when it was slow or failing while a shard had a
	// finding, the shard's finding is where to look.
	kindOf := map[string]*mdNode{}
	for k := range ws.Nodes {
		kindOf[ws.Nodes[k].Label] = &ws.Nodes[k]
	}
	for i := range fs {
		f := &fs[i]
		n := kindOf[f.Node]
		if n == nil || n.Kind != "mongos" || f.Cause != "" || (f.Rule != "latency" && f.Rule != "errors" && f.Rule != "queue" && f.Rule != "timeouts") {
			continue
		}
		best, bestSpan := -1, 0.0
		for j := range fs {
			g := &fs[j]
			m := kindOf[g.Node]
			// What holds for the whole window explains nothing in particular.
			whole := g.Rule == "overcommit" || g.Rule == "shard-skew" || g.Rule == "forecast" || strings.HasPrefix(g.Rule, "setting")
			if i == j || g.Level == "info" || m == nil || m.Role != "shard member" || g.Rule == f.Rule || whole || !overlaps(g, f) {
				continue
			}
			// The shard's own root, not one of its consequences.
			if g.Cause != "" && byID[g.Cause] != nil && kindOf[byID[g.Cause].Node] != nil && kindOf[byID[g.Cause].Node].Role == "shard member" {
				continue
			}
			// The most overlap, and of equals the tightest.
			span := math.Min(g.To, f.To) - math.Max(g.From, f.From)
			if span > bestSpan+1 || (best >= 0 && math.Abs(span-bestSpan) <= 1 && g.To-g.From < fs[best].To-fs[best].From) || best < 0 && span > 0 {
				best, bestSpan = j, span
			}
		}
		if best >= 0 {
			f.Cause = fs[best].ID
			f.Detail = strings.TrimSpace(f.Detail + " Over the same seconds " + fs[best].Node + ", a shard behind this router, had the finding this is listed under.")
		}
	}
	// Rebuild Explains from Cause, drop dangling causes, break cycles.
	for i := range fs {
		fs[i].Explains = nil
		if fs[i].Cause != "" && byID[fs[i].Cause] == nil {
			fs[i].Cause = ""
		}
	}
	for i := range fs {
		seen := map[string]bool{fs[i].ID: true}
		for p := byID[fs[i].Cause]; p != nil; p = byID[p.Cause] {
			if seen[p.ID] {
				fs[i].Cause = ""
				break
			}
			seen[p.ID] = true
		}
	}
	for i := range fs {
		if c := byID[fs[i].Cause]; c != nil {
			c.Explains = append(c.Explains, fs[i].ID)
		}
	}
	for pass := 0; pass < 6; pass++ {
		for i := range fs {
			if c := byID[fs[i].Cause]; c != nil && fdLevelRank(fs[i].Level) > fdLevelRank(c.Level) && c.Rule != "bulk-write" && c.Rule != "index-build" {
				c.Level = fs[i].Level
			}
		}
	}
	out.Findings = fdOrder(fs)
	if out.Findings == nil {
		out.Findings = []fdFinding{}
	}
	for _, f := range out.Findings {
		if f.Level != "info" {
			out.Quiet = false
		}
	}
	// Events: one per thing that happened to the set.
	sort.SliceStable(out.Events, func(i, j int) bool { return out.Events[i].T < out.Events[j].T })
	var evs []fdEvent
	for _, e := range out.Events {
		dup := false
		if e.Scope == "set" || e.Scope == "cluster" {
			for k := len(evs) - 1; k >= 0 && e.T-evs[k].T < 12; k-- {
				p := &evs[k]
				if p.Kind == e.Kind && p.Scope == e.Scope && p.Node != e.Node {
					if strings.HasPrefix(e.Title, "Elected") || strings.HasPrefix(e.Title, "Stepped") {
						p.Title, p.Detail, p.Node = e.Title, e.Detail, e.Node
					}
					dup = true
					break
				}
			}
		}
		if !dup {
			evs = append(evs, e)
		}
	}
	out.Events = evs
	if out.Events == nil {
		out.Events = []fdEvent{}
	}
	out.Account = mdAccount(ws, per, out)
	return out
}

// mdOvercommit is the prediction that would have saved the lab's host: add up what the
// mongod on one machine are each allowed for their cache and compare it with the machine.
// Every mongod sizes its cache from the memory it can see, so sixteen of them on a 26 GiB
// host are each allowed 12.5 GiB. They fit while their data is small; the day the data
// grows, the kernel starts killing them. That is knowable before it happens.
func mdOvercommit(ws *mdWorkspace, from, to float64) []fdFinding {
	type host struct {
		labels           []string
		cache, used, mem float64
		top              float64
		first            *mdNode
		peak             map[string]float64 // each process's cache at its fullest
	}
	hosts := map[int]*host{}
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		c, err := n.capture()
		if err != nil || n.Kind == "mongos" {
			continue
		}
		a := c.anatomy()
		if to < a.From || from > a.To {
			continue
		}
		_, bk, err := c.buckets([]string{"serverStatus.wiredTiger.cache.maximum bytes configured", "serverStatus.wiredTiger.cache.bytes currently in the cache"}, math.Max(from, a.From), math.Min(to, a.To), 1)
		if err != nil || bk[0].Max == nil || math.IsNaN(bk[0].Max[0]) {
			continue
		}
		h := hosts[n.HostGroup]
		if h == nil {
			h = &host{first: n, mem: a.MemMB * (1 << 20)}
			hosts[n.HostGroup] = h
		}
		h.labels = append(h.labels, n.Label)
		h.cache += bk[0].Max[0]
		if h.peak == nil {
			h.peak = map[string]float64{}
		}
		if bk[1].Max != nil && !math.IsNaN(bk[1].Max[0]) {
			h.peak[n.Label] = bk[1].Max[0]
			h.used += bk[1].Max[0]
			// The evidence is drawn for the process whose cache grew furthest.
			if bk[1].Max[0] > h.top {
				h.top, h.first = bk[1].Max[0], n
			}
		}
	}
	var out []fdFinding
	for g, h := range hosts {
		if h.mem <= 0 || h.cache <= 0.8*h.mem {
			continue
		}
		lvl := "warn"
		if h.used > 0.5*h.mem {
			lvl = "crit"
		}
		title := fmt.Sprintf("The %d mongod on this host may use %s of cache between them; the host has %s", len(h.labels), fgBytes(h.cache), fgBytes(h.mem))
		if len(h.labels) == 1 {
			title = fmt.Sprintf("%s may use %s for its cache on a host with %s", h.labels[0], fgBytes(h.cache), fgBytes(h.mem))
		}
		out = append(out, fdFinding{ID: fmt.Sprintf("overcommit-%d", g), Rule: "overcommit", Level: lvl, Scope: "host", Node: h.first.Label,
			Title: title,
			Detail: fmt.Sprintf("Each mongod sizes its cache from the memory it can see (half of it, less half a gigabyte), and each of these saw the whole host. At their fullest in this window their caches held %s together. They fit only while their data is smaller than that allowance: as the data and the load grow, each cache grows towards its own limit, the host runs out, and the kernel kills one of them. Processes: %s.",
				fgBytes(h.used), mdList(h.labels, 8)),
			Action: "Set storage.wiredTiger.engineConfig.cacheSizeGB on each so that the caches together take about 60% of the host, or give each container a memory limit, which mongod then sizes its cache from. " + mdCacheSplit(h.peak, 0.6*h.mem) + " It can be changed without a restart: db.adminCommand({setParameter: 1, wiredTigerEngineRuntimeConfig: \"cache_size=2G\"}) (and written to the configuration file, or it is lost at the next start).",
			From:   from, To: to, Confidence: "derived",
			Evidence: []fdRef{refVal("cache allowed", "serverStatus.wiredTiger.cache.maximum bytes configured", "bytes"), refVal("cache in use", "serverStatus.wiredTiger.cache.bytes currently in the cache", "bytes"),
				{Label: "memory available on the host", Expr: fgQ("systemMetrics.memory.MemAvailable_kb"), Unit: "KiB"}}})
	}
	return out
}

// mdCacheSplit is what the change would be: a budget divided between the processes in
// proportion to how much of its cache each used at its fullest in the window, none below
// 256 MiB, rounded to a tenth of a gigabyte as cacheSizeGB takes it.
func mdCacheSplit(peak map[string]float64, budget float64) string {
	if len(peak) == 0 || budget <= 0 {
		return ""
	}
	type kv struct {
		n string
		v float64
	}
	var all []kv
	total := 0.0
	for n, v := range peak {
		all = append(all, kv{n, v})
		total += v
	}
	if total <= 0 {
		return ""
	}
	floor := float64(256 << 20)
	sort.Slice(all, func(i, j int) bool { return all[i].v > all[j].v || (all[i].v == all[j].v && all[i].n < all[j].n) })
	// Floors first, then the rest in proportion to use.
	rest := budget - floor*float64(len(all))
	if rest < 0 {
		rest = 0
	}
	var parts []string
	sum := 0.0
	small := 0
	for _, e := range all {
		gb := math.Round((floor+rest*e.v/total)/(1<<30)*10) / 10
		if gb <= 0.3 {
			small++
			sum += 0.25
			continue
		}
		sum += gb
		parts = append(parts, fmt.Sprintf("%s %.1f", e.n, gb))
	}
	out := "A split that fits, in proportion to how much of its cache each used at its fullest here (cacheSizeGB): " + strings.Join(parts, ", ")
	if small > 0 {
		if len(parts) > 0 {
			out += fmt.Sprintf(", and 0.25 for the other %d", small)
		} else {
			out += fmt.Sprintf("0.25 for each of the %d", small)
		}
	}
	return out + fmt.Sprintf("; %.1f GB together.", sum)
}

// mdGroupWords is how a finding that several processes of one host share is titled.
var mdGroupWords = map[string]string{
	"stall":           "%d processes missed their own diagnostics, %s to %s",
	"journal":         "Journal syncs slowed on %d processes at once, %s to %s",
	"checkpoint":      "Checkpoints ran long on %d processes, %s to %s",
	"latency":         "Operations slowed on %d processes at once, %s to %s",
	"queue":           "Operations queued for admission on %d processes at once, %s to %s",
	"ping":            "Round trips between members rose on %d links, %s to %s",
	"apply-buffer":    "%d members fetched faster than they applied, %s to %s",
	"checkpoint-slow": "Checkpoints slowed on %d processes, %s to %s",
	"index-build":     "An index build ran on %d members, %s to %s",
	"sort-spill":      "Sorts spilled to disk on %d processes, %s to %s",
	// Settings hold for the whole window: no times.
	"setting-fds":   "%d mongod on this host may open too few files",
	"setting-cores": "%d mongod on this host may use fewer cores than it has",
	"setting-cache": "%d mongod on this host have a full cache and memory to spare",
	"setting-oplog": "The oplog crowds the cache of %d mongod on this host",
}

// mdGroupSame folds the same finding on several processes of one host into one. Sixteen
// processes that each missed their samples in the same five minutes are one thing that
// happened to a host, with sixteen witnesses, not sixteen findings.
func mdGroupSame(ws *mdWorkspace, fs []fdFinding) []fdFinding {
	hostOf := map[string]int{}
	setOf := map[string]string{}
	for _, n := range ws.Nodes {
		hostOf[n.Label] = n.HostGroup
		setOf[n.Label] = n.ReplSet
	}
	gone := make([]bool, len(fs))
	redirect := map[string]string{}
	for i := range fs {
		words, ok := mdGroupWords[fs[i].Rule]
		if gone[i] || !ok || fs[i].Scope == "host" {
			continue
		}
		members := []int{i}
		lo, hi := fs[i].From, fs[i].To
		for grew := true; grew; {
			grew = false
			for j := range fs {
				if j == i || gone[j] || fs[j].Rule != fs[i].Rule || hostOf[fs[j].Node] != hostOf[fs[i].Node] {
					continue
				}
				// An index build or a member's apply belongs to its set: two sets on one
				// host building at once are two builds.
				if (fs[i].Rule == "index-build" || fs[i].Rule == "apply-buffer") && setOf[fs[j].Node] != setOf[fs[i].Node] {
					continue
				}
				in := false
				for _, m := range members {
					in = in || m == j
				}
				if in || fs[j].From > hi+30 || fs[j].To < lo-30 {
					continue
				}
				members = append(members, j)
				lo, hi = math.Min(lo, fs[j].From), math.Max(hi, fs[j].To)
				grew = true
			}
		}
		nodes := map[string]bool{}
		for _, m := range members {
			nodes[fs[m].Node] = true
		}
		if len(members) < 3 || (len(nodes) < 3 && fs[i].Rule != "ping") {
			continue
		}
		sort.Slice(members, func(a, b int) bool { return fs[members[a]].From < fs[members[b]].From })
		g := fs[members[0]]
		count := len(nodes)
		if g.Rule == "ping" {
			count = len(members)
		}
		if strings.Count(words, "%s") == 2 {
			g.Title = fmt.Sprintf(words, count, fgClock(lo), fgClock(hi))
		} else {
			g.Title = fmt.Sprintf(words, count)
		}
		g.Scope, g.Subject = "host", ""
		g.From, g.To = lo, hi
		var lines []string
		causes := map[string]int{}
		for k, m := range members {
			f := &fs[m]
			if fdLevelRank(f.Level) > fdLevelRank(g.Level) {
				g.Level = f.Level
			}
			if k < 8 {
				t := f.Title
				if !strings.Contains(t, f.Node) {
					t = f.Node + ": " + t
				}
				lines = append(lines, t)
			}
			if f.Cause != "" {
				causes[f.Cause]++
			}
			if f.Node != g.Node {
				dup := false
				for _, w := range g.Witnesses {
					dup = dup || w == f.Node
				}
				if !dup {
					g.Witnesses = append(g.Witnesses, f.Node)
				}
			}
			if k > 0 {
				gone[m] = true
				redirect[f.ID] = g.ID
			}
		}
		if n := len(members) - len(lines); n > 0 {
			lines = append(lines, fmt.Sprintf("and %d more", n))
		}
		g.Detail = "Seen on several processes of one host over the same stretch, which makes it the host's, or something they share, and not any one of them: " + strings.Join(lines, "; ") + "."
		best := 0
		for c, n := range causes {
			if n > best {
				best, g.Cause = n, c
			}
		}
		fs[members[0]] = g
	}
	var out []fdFinding
	for i := range fs {
		if gone[i] {
			continue
		}
		if to, ok := redirect[fs[i].Cause]; ok {
			fs[i].Cause = to
		}
		out = append(out, fs[i])
	}
	return out
}

// mdList joins up to max items and counts the rest.
func mdList(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:max], ", ") + fmt.Sprintf(" and %d more", len(items)-max)
}

// mdAccount says in sentences what the processes did.
// mdWeight orders findings of one level for the account: what ended a process, lost
// writes or took a set's majority first, then what limited the work, then the rest.
var mdWeight = map[string]int{
	"memory": 3, "overcommit": 3, "restart": 3, "rollback": 3, "no-majority": 3, "disk-space": 3, "stall": 3, "swap": 3, "state": 3,
	"scan": 2, "conflicts": 2, "lag": 2, "member-down": 2, "election": 2, "cache-read": 2, "cache-dirty": 2, "cache-full": 2, "evict-app": 2,
	"queue": 2, "shard-skew": 2, "conn-limit": 2, "conn-refused": 2, "disk": 2, "cpu": 2, "index-build": 2, "forecast": 2,
}

func mdAccount(ws *mdWorkspace, per []*fdReading, rd *mdReading) []string {
	var out []string
	sets := map[string]int{}
	routers, version := 0, ""
	var versions []string
	for _, n := range ws.Nodes {
		if n.Anatomy == nil {
			continue
		}
		if n.Kind == "mongos" {
			routers++
		} else {
			sets[n.ReplSet]++
		}
		if n.Version != "" && !mlHas(versions, n.Version) {
			versions = append(versions, n.Version)
		}
	}
	sort.Strings(versions)
	if len(versions) > 0 {
		version = strings.Join(versions, ", ")
		if len(versions) > 1 {
			version = strings.Join(versions[:len(versions)-1], ", ") + " and " + versions[len(versions)-1]
		}
	}
	var what []string
	var names []string
	for s := range sets {
		names = append(names, s)
	}
	sort.Strings(names)
	for _, s := range names {
		if s == "" {
			what = append(what, fmt.Sprintf("%d standalone", sets[s]))
		} else {
			what = append(what, fmt.Sprintf("%s (%d of its members)", s, sets[s]))
		}
	}
	if routers > 0 {
		what = append(what, fmt.Sprintf("%d router(s)", routers))
	}
	head := strings.Join(what, ", ") + ": " + fgDay(rd.From) + " to " + fgClock(rd.To) + " (" + fgDur(rd.To-rd.From) + ")"
	if version != "" {
		head += ", MongoDB " + version
	}
	out = append(out, head+".")
	// Start-up.
	var starts, firsts []string
	first, last := 0.0, 0.0
	for _, e := range rd.Events {
		if e.Kind == "start" {
			starts = append(starts, e.Node)
			if first == 0 || e.T < first {
				first = e.T
			}
			if e.T > last {
				last = e.T
			}
		}
		if e.Kind == "election" && strings.Contains(e.Title, "first election") {
			firsts = append(firsts, e.Node+" at "+fgClock(e.T))
		}
	}
	if len(starts) > 0 {
		s := "The capture begins at start-up: " + mdList(starts, 4)
		if len(starts) > 1 {
			s += " started between " + fgClock(first) + " and " + fgClock(last)
		} else {
			s += " started at " + fgClock(first)
		}
		if len(firsts) > 0 {
			s += "; first elections won by " + mdList(firsts, 5)
		}
		out = append(out, s+". Start-up is described here and not judged.")
	}
	// Workload: the busiest process of each kind.
	best, bi := 0.0, -1
	for i, p := range per {
		if p != nil && p.Load["ops"] > best {
			best, bi = p.Load["ops"], i
		}
	}
	if bi >= 0 && best >= 1 {
		l := per[bi].Load
		s := fmt.Sprintf("Typical load on %s, the busiest: %s operations a second", ws.Nodes[bi].Label, fgNum(best))
		if l["readMs"] > 0 {
			s += ", reads answered in " + fgMs(l["readMs"])
		}
		if l["writeMs"] > 0 {
			s += ", writes in " + fgMs(l["writeMs"])
		}
		out = append(out, s+" (medians over the window).")
	}
	// What happened, in order.
	byID := map[string]*fdFinding{}
	for i := range rd.Findings {
		byID[rd.Findings[i].ID] = &rd.Findings[i]
	}
	var roots []fdFinding
	for _, f := range rd.Findings {
		if f.Cause == "" && f.Worst != "info" {
			roots = append(roots, f)
		}
	}
	// An account is read, not scanned: past a dozen things it keeps the dozen that weigh
	// most (the most serious, then what a process or its data did not survive before what
	// only slowed it, then those with the most under them, then the longest) and says how
	// many it left for the list below.
	left := 0
	if keep := 12; len(roots) > keep {
		under := func(f *fdFinding) int { return len(f.Explains) }
		sort.SliceStable(roots, func(i, j int) bool {
			a, b := &roots[i], &roots[j]
			if ra, rb := fdLevelRank(a.Worst), fdLevelRank(b.Worst); ra != rb {
				return ra > rb
			}
			if wa, wb := mdWeight[a.Rule], mdWeight[b.Rule]; wa != wb {
				return wa > wb
			}
			// One with its statement named is one somebody can act on.
			if (a.Statement != nil) != (b.Statement != nil) {
				return a.Statement != nil
			}
			if ua, ub := under(a), under(b); ua != ub {
				return ua > ub
			}
			return a.To-a.From > b.To-b.From
		})
		left = len(roots) - keep
		roots = roots[:keep]
	}
	sort.SliceStable(roots, func(i, j int) bool { return roots[i].From < roots[j].From })
	if len(roots) == 0 {
		out = append(out, "Nothing limited these processes in this window: no condition held long enough, with enough behind it, to be a finding.")
	}
	for _, f := range roots {
		s := f.Title
		switch {
		case f.Scope == "host" && len(f.Witnesses) > 0:
			s = fmt.Sprintf("On the host of %s and %d more: %s", f.Node, len(f.Witnesses), s)
		case f.Node != "" && f.Scope != "set" && !strings.Contains(s, f.Node):
			s = f.Node + ": " + s
		}
		if len(f.Explains) > 0 {
			// Everything under it, and the most serious thing directly under it by name.
			var count func(id string) int
			count = func(id string) int {
				n := 0
				for _, k := range byID[id].Explains {
					if byID[k] != nil {
						n += 1 + count(k)
					}
				}
				return n
			}
			var lead *fdFinding
			for _, k := range f.Explains {
				if c := byID[k]; c != nil && (lead == nil || fdLevelRank(c.Worst) > fdLevelRank(lead.Worst)) {
					lead = c
				}
			}
			total := count(f.ID)
			if lead != nil {
				s += ". It led to: " + strings.ToLower(lead.Title[:1]) + lead.Title[1:]
				if total > 1 {
					if total == 2 {
						s += ", and 1 more finding under that"
					} else {
						s += fmt.Sprintf(", and %d more findings under that", total-1)
					}
				}
			}
		}
		if len(f.Witnesses) > 0 && f.Scope != "host" {
			s += " (also seen by " + mdList(f.Witnesses, 4) + ")"
		}
		out = append(out, s+".")
	}
	if left > 0 {
		out = append(out, fmt.Sprintf("%d more things of less weight were found; they are listed below with these, in order. A shorter window is read on its own.", left))
	}
	// Retention.
	for _, n := range ws.Nodes {
		if a := n.Anatomy; a != nil && a.PerDay > 0 {
			capMB := 200.0
			if c, err := n.capture(); err == nil {
				for _, p := range c.Params {
					if strings.HasSuffix(p.Name, "diagnosticDataCollectionDirectorySizeMB") {
						if v, err := strconv.ParseFloat(p.Value, 64); err == nil && v > 0 {
							capMB = v
						}
					}
				}
			}
			out = append(out, fmt.Sprintf("%s writes about %s of diagnostic data a day; its directory is capped at %.0f MB, so it keeps about %s. An incident older than that is no longer in it.",
				n.Label, fgBytes(a.PerDay), capMB, fgDur(capMB*(1<<20)/a.PerDay*86400)))
			break
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------
// Taking files in.

// mdFile is one file of an upload with the path it had.
type mdFile struct {
	Path string
	Data []byte
}

// mdMaxUpload bounds one upload. The store itself has no limit; this is the request.
const mdMaxUpload = 2 << 30

// mdUnpack flattens archives into files, keeping paths.
func mdUnpack(p string, data []byte, depth int, out *[]mdFile, total *int64) {
	if depth > 4 || len(data) == 0 {
		return
	}
	switch {
	case len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b:
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return
		}
		inner, err := io.ReadAll(io.LimitReader(zr, mdMaxUpload))
		if err != nil && len(inner) == 0 {
			return
		}
		name := strings.TrimSuffix(strings.TrimSuffix(p, ".gz"), ".tgz")
		if len(inner) > 262 && string(inner[257:262]) == "ustar" {
			tr := tar.NewReader(bytes.NewReader(inner))
			for {
				h, err := tr.Next()
				if err != nil {
					break
				}
				if h.Typeflag != tar.TypeReg || h.Size <= 0 {
					continue
				}
				b, err := io.ReadAll(io.LimitReader(tr, mdMaxUpload))
				if err != nil {
					continue
				}
				mdUnpack(path.Join(strings.TrimSuffix(name, ".tar"), h.Name), b, depth+1, out, total)
			}
			return
		}
		mdUnpack(name, inner, depth+1, out, total)
	case len(data) > 4 && data[0] == 'P' && data[1] == 'K' && data[2] == 3 && data[3] == 4:
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				continue
			}
			b, _ := io.ReadAll(io.LimitReader(rc, mdMaxUpload))
			rc.Close()
			mdUnpack(path.Join(strings.TrimSuffix(p, ".zip"), f.Name), b, depth+1, out, total)
		}
	case len(data) > 262 && string(data[257:262]) == "ustar":
		tr := tar.NewReader(bytes.NewReader(data))
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			if h.Typeflag != tar.TypeReg || h.Size <= 0 {
				continue
			}
			b, err := io.ReadAll(io.LimitReader(tr, mdMaxUpload))
			if err != nil {
				continue
			}
			mdUnpack(path.Join(strings.TrimSuffix(p, ".tar"), h.Name), b, depth+1, out, total)
		}
	default:
		*total += int64(len(data))
		*out = append(*out, mdFile{Path: filepath.ToSlash(p), Data: data})
	}
}

// mdIsFTDC reports whether a file is diagnostic data: by its name, or by its first bytes.
func mdIsFTDC(f mdFile) bool {
	base := path.Base(f.Path)
	if strings.HasPrefix(base, "metrics.") {
		return true
	}
	if len(f.Data) < 32 {
		return false
	}
	n := int(int32(uint32(f.Data[0]) | uint32(f.Data[1])<<8 | uint32(f.Data[2])<<16 | uint32(f.Data[3])<<24))
	return n > 16 && n <= len(f.Data) && f.Data[4] == 0x09 && string(f.Data[5:9]) == "_id\x00"
}

// mdIsMongoLog reports whether a file is a mongod or mongos log.
func mdIsMongoLog(f mdFile) bool {
	head := f.Data
	if len(head) > 4096 {
		head = head[:4096]
	}
	s := string(head)
	if strings.HasPrefix(strings.TrimSpace(s), `{"t":{"$date"`) {
		return true
	}
	// 4.2 and older: "2020-01-01T00:00:00.000+0000 I  NETWORK  [conn1] …"
	if len(s) > 40 && s[4] == '-' && s[10] == 'T' && (strings.Contains(s[:60], " I ") || strings.Contains(s[:60], " W ") || strings.Contains(s[:60], " E ")) && strings.Contains(s[:80], "[") {
		return true
	}
	return false
}

// mdGroup sorts an upload's files into processes. Files are grouped by the directory
// they sit in: a diagnostic.data directory belongs with the log beside it, and two
// members' files, which have the same names, are never merged.
func mdGroup(files []mdFile) []mdInput {
	type grp struct {
		ftdc []ftdcNamed
		logs []mdFile
		prof [][]byte
	}
	groups := map[string]*grp{}
	var order []string
	get := func(k string) *grp {
		if groups[k] == nil {
			groups[k] = &grp{}
			order = append(order, k)
		}
		return groups[k]
	}
	home := func(p string) string {
		dir := path.Dir(p)
		// The process's directory is the one that holds diagnostic.data, not it.
		if b := path.Base(dir); b == "diagnostic.data" || strings.HasSuffix(b, ".diagnostic.data") {
			dir = path.Dir(dir)
		}
		return dir
	}
	for _, f := range files {
		switch {
		case mdIsFTDC(f):
			g := get(home(f.Path))
			g.ftdc = append(g.ftdc, ftdcNamed{Name: path.Base(f.Path), Data: f.Data})
		case mdIsMongoLog(f):
			g := get(home(f.Path))
			g.logs = append(g.logs, f)
		case msIsProfile(f):
			g := get(home(f.Path))
			for _, r := range msParseProfile(f.Data) {
				if js, err := json.Marshal(r.Attr); err == nil {
					g.prof = append(g.prof, js)
				}
			}
		}
	}
	var out []mdInput
	for _, k := range order {
		g := groups[k]
		in := mdInput{Files: g.ftdc, Profile: g.prof}
		if k != "." && k != "/" && k != "" {
			in.Label = path.Base(k)
			for _, suffix := range []string{"_log_diagnostic_data"} {
				in.Label = strings.TrimSuffix(in.Label, suffix)
			}
		}
		if len(g.logs) > 0 {
			// Rotated logs sort by name; the live one has the shortest name and is last.
			sort.Slice(g.logs, func(i, j int) bool {
				a, b := path.Base(g.logs[i].Path), path.Base(g.logs[j].Path)
				if len(a) != len(b) && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a)) {
					return len(a) > len(b)
				}
				return a < b
			})
			var buf bytes.Buffer
			for _, l := range g.logs {
				buf.Write(l.Data)
				if n := len(l.Data); n > 0 && l.Data[n-1] != '\n' {
					buf.WriteByte('\n')
				}
			}
			in.Log = buf.Bytes()
			in.LogName = path.Base(g.logs[len(g.logs)-1].Path)
		}
		out = append(out, in)
	}
	return out
}

// ---------------------------------------------------------------------------------------
// HTTP.

func (a *App) mdOwned(w http.ResponseWriter, r *http.Request) (*mdWorkspace, bool) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	ws := mdGet(r.PathValue("id"))
	if ws == nil || ws.Owner != u.ID {
		writeErr(w, http.StatusNotFound, "no such workspace")
		return nil, false
	}
	return ws, true
}

func mdWindow(r *http.Request) (float64, float64) {
	q := r.URL.Query()
	f, _ := strconv.ParseFloat(q.Get("from"), 64)
	t, _ := strconv.ParseFloat(q.Get("to"), 64)
	return f, t
}

// handleMDOpen reads MongoDB nodes of a stack: each one's diagnostic data and its log.
func (a *App) handleMDOpen(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in struct {
		StackID int64    `json:"stackId"`
		NodeIDs []string `json:"nodeIds"`
		Logs    *bool    `json:"logs"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.StackID == 0 {
		writeErr(w, http.StatusBadRequest, "stackId is required")
		return
	}
	want := map[string]bool{}
	for _, id := range in.NodeIDs {
		want[id] = true
	}
	var targets []qrTarget
	stackName := ""
	for _, t := range a.listPktTargets() {
		if t.Engine == pktEngineMongoDB && t.StackID == in.StackID && (len(want) == 0 || want[t.NodeID]) {
			targets = append(targets, t)
			stackName = t.StackName
		}
	}
	if len(targets) == 0 {
		writeErr(w, http.StatusNotFound, "no running MongoDB node to read in that stack")
		return
	}
	withLogs := in.Logs == nil || *in.Logs
	ins := make([]mdInput, len(targets))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, t := range targets {
		wg.Add(1)
		go func(i int, t qrTarget) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ins[i] = a.mdReadNode(r.Context(), t, withLogs)
		}(i, t)
	}
	wg.Wait()
	label := stackName
	if len(targets) == 1 {
		label = targets[0].Label
	}
	ws, err := mdBuild(label, "stack", u.ID, in.StackID, stackName, ins)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	mdCarryMarks(ws)
	writeJSON(w, http.StatusOK, ws)
}

// mdLogLines is how much of a node's log is read with its diagnostic data.
const mdLogLines = 400000

func (a *App) mdReadNode(ctx context.Context, t qrTarget, withLogs bool) mdInput {
	in := mdInput{Label: mdShortLabel(t.Label), StackID: t.StackID, NodeID: t.NodeID}
	dep, _, err := a.ftdcTarget(t.StackID, t.NodeID)
	if err != nil {
		in.Err = err.Error()
		return in
	}
	files, err := a.ftdcReadNode(ctx, dep.ContainerID)
	if err != nil {
		in.Err = err.Error()
	} else {
		in.Files = files
	}
	if withLogs {
		if text, p, err := a.lsTailRaw(ctx, dep.ContainerID, pktEngineMongoDB, mdLogLines); err == nil && text != "" {
			in.Log, in.LogName = []byte(text), p
		}
	}
	return in
}

// mdShortLabel takes "cluster · node" down to the node.
func mdShortLabel(s string) string {
	if i := strings.LastIndex(s, "·"); i >= 0 {
		return strings.TrimSpace(s[i+len("·"):])
	}
	return s
}

// handleMDUpload takes any mix of diagnostic.data files, logs and archives of them.
func (a *App) handleMDUpload(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, mdMaxUpload)
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid upload")
		return
	}
	// A browser strips directories from file names, so the page sends the relative
	// paths beside the files, in the same order.
	var paths []string
	json.Unmarshal([]byte(r.FormValue("paths")), &paths)
	var files []mdFile
	var total int64
	idx := 0
	for _, fh := range r.MultipartForm.File["files"] {
		f, err := fh.Open()
		if err != nil {
			idx++
			continue
		}
		data, _ := io.ReadAll(f)
		f.Close()
		p := fh.Filename
		if idx < len(paths) && paths[idx] != "" {
			p = paths[idx]
		}
		idx++
		mdUnpack(p, data, 0, &files, &total)
	}
	ins := mdGroup(files)
	if len(ins) == 0 {
		writeErr(w, http.StatusBadRequest, "nothing in that upload is MongoDB diagnostic data, a mongod/mongos log or an export of system.profile")
		return
	}
	label := strings.TrimSpace(r.FormValue("label"))
	if label == "" {
		label = "Upload " + time.Now().Format("2006-01-02 15:04")
	}
	ws, err := mdBuild(label, "upload", u.ID, 0, "", ins)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

func (a *App) handleMDList(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	type row struct {
		ID      string  `json:"id"`
		Label   string  `json:"label"`
		Source  string  `json:"source"`
		Created string  `json:"created"`
		Nodes   int     `json:"nodes"`
		From    float64 `json:"from"`
		To      float64 `json:"to"`
	}
	out := []row{}
	if dir, err := mdDir(); err == nil {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if ws := mdGet(e.Name()); ws != nil && ws.Owner == u.ID {
				out = append(out, row{ws.ID, ws.Label, ws.Source, ws.Created, len(ws.Nodes), ws.From, ws.To})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleMDGet(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	ws.restoreLogs()
	writeJSON(w, http.StatusOK, ws)
}

// restoreLogs rebuilds the workspace's log bundle from the copies kept on disk when a
// restart of DBCanvas has dropped the one in memory.
func (ws *mdWorkspace) restoreLogs() {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.LogBundle == "" || lsGet(ws.LogBundle) != nil {
		return
	}
	dir, err := mdDir()
	if err != nil {
		return
	}
	var logs []lsInput
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.LogSrc < 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, ws.ID, "logs", n.Key+".log"))
		if err != nil {
			n.LogSrc = -1
			continue
		}
		n.LogSrc = len(logs)
		logs = append(logs, lsInput{Name: n.Label, Path: n.LogFile, Origin: "node", Engine: pktEngineMongoDB, Data: data})
	}
	if len(logs) == 0 {
		ws.LogBundle = ""
		ws.Notes = append(ws.Notes, "The logs of this workspace are no longer held; read the nodes again to have them back.")
		return
	}
	origin := "upload"
	if ws.Source == "stack" {
		origin = "node"
	}
	ws.LogBundle = lsNewBundle(ws.Label, origin, ws.StackID, ws.StackName, logs).ID
	ws.readings, ws.stmts = nil, nil
	ws.save()
}

func (a *App) handleMDDelete(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	mdSpaces.Lock()
	delete(mdSpaces.m, ws.ID)
	mdSpaces.Unlock()
	if ws.LogBundle != "" {
		lsForget(ws.LogBundle)
	}
	if dir, err := mdDir(); err == nil {
		os.RemoveAll(filepath.Join(dir, ws.ID))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) handleMDReading(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	from, to := mdWindow(r)
	rd, err := ws.read(from, to)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.msIndexNotes(ws, nil, rd)
	writeJSON(w, http.StatusOK, rd)
}

// handleMDSeries evaluates expressions on one or more processes over a window.
func (a *App) handleMDSeries(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	var in struct {
		Nodes []string    `json:"nodes"`
		From  float64     `json:"from"`
		To    float64     `json:"to"`
		N     int         `json:"n"`
		Exprs []fxRequest `json:"exprs"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Exprs) == 0 || len(in.Nodes) == 0 {
		writeErr(w, http.StatusBadRequest, "nodes and exprs are required")
		return
	}
	if len(in.Exprs) > 400 || len(in.Nodes) > 64 {
		writeErr(w, http.StatusBadRequest, "at most 400 expressions on 64 processes at a time")
		return
	}
	if in.From <= 0 {
		in.From = ws.From
	}
	if in.To <= 0 {
		in.To = ws.To
	}
	if in.N <= 0 {
		in.N = 600
	}
	out := map[string]*fxResult{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, key := range in.Nodes {
		n := ws.node(key)
		if n == nil || n.Capture == "" {
			continue
		}
		wg.Add(1)
		go func(n *mdNode) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c, err := n.capture()
			if err != nil {
				return
			}
			res, err := c.series(in.Exprs, in.From, in.To, in.N)
			if err != nil {
				return
			}
			mu.Lock()
			out[n.Key] = res
			mu.Unlock()
		}(n)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, out)
}

func (a *App) mdNodeCapture(w http.ResponseWriter, r *http.Request, key string) (*mdWorkspace, *fsCapture, bool) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return nil, nil, false
	}
	n := ws.node(key)
	if n == nil {
		writeErr(w, http.StatusNotFound, "no such process in this workspace")
		return nil, nil, false
	}
	c, err := n.capture()
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return nil, nil, false
	}
	return ws, c, true
}

func (a *App) handleMDCatalogue(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	_, c, ok := a.mdNodeCapture(w, r, q.Get("node"))
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 400
	}
	writeJSON(w, http.StatusOK, c.catalogue(q.Get("q"), q.Get("prefix"), q.Get("moving") == "1", limit))
}

var errNoWindow = fmt.Errorf("choose a window first")

func (a *App) handleMDExplain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node     string  `json:"node"`
		From     float64 `json:"from"`
		To       float64 `json:"to"`
		BaseFrom float64 `json:"baseFrom"`
		BaseTo   float64 `json:"baseTo"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	_, c, ok := a.mdNodeCapture(w, r, in.Node)
	if !ok {
		return
	}
	res, err := c.explain(in.From, in.To, in.BaseFrom, in.BaseTo, 120)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleMDCharts is the chosen charts of one process over a window: the same sixty the
// FTDC Summary drew, read through the store.
func (a *App) handleMDCharts(w http.ResponseWriter, r *http.Request) {
	_, c, ok := a.mdNodeCapture(w, r, r.URL.Query().Get("node"))
	if !ok {
		return
	}
	from, to := mdWindow(r)
	cf, ct := c.window()
	if from <= 0 {
		from = cf
	}
	if to <= 0 {
		to = ct
	}
	d, err := c.view(from, to, 3000)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ftdcSummarise(d))
}

// handleMDParams is the server's parameters as the capture recorded them.
func (a *App) handleMDParams(w http.ResponseWriter, r *http.Request) {
	_, c, ok := a.mdNodeCapture(w, r, r.URL.Query().Get("node"))
	if !ok {
		return
	}
	type row struct {
		Name    string  `json:"name"`
		Value   string  `json:"value"`
		T       float64 `json:"t"`
		Changed bool    `json:"changed,omitempty"`
		Prev    string  `json:"prev,omitempty"`
	}
	cur := map[string]int{}
	rows := []row{}
	for _, p := range c.Params {
		name := strings.TrimPrefix(strings.TrimPrefix(p.Name, "getParameter."), "getClusterParameter.clusterParameters.")
		if i, ok := cur[name]; ok {
			rows[i].Prev, rows[i].Value, rows[i].T, rows[i].Changed = rows[i].Value, p.Value, p.T, true
			continue
		}
		cur[name] = len(rows)
		rows = append(rows, row{Name: name, Value: p.Value, T: p.T})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	facts := map[string]string{}
	for k, v := range c.Meta {
		facts[k] = v
	}
	writeJSON(w, http.StatusOK, map[string]any{"params": rows, "header": facts})
}
