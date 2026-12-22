package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// corereaders_graph.go — the readers' envelopes, and the one wait-for graph joined from them
// (spec section 6).
//
// Every reader may contribute nodes and edges ("A waits for B"). They are merged by node id; an
// object that a reader says somebody "holds" is collapsed onto its holder, so a waiter on
// `obj:LOCK_log` becomes a waiter on the thread holding LOCK_log. Roots are what others wait on
// and that wait on nothing inside the process themselves (a thread in a system call on a file, an
// idle session holding locks); "behind" counts everything waiting on a root, transitively.

// coreEnvelope is a reader's one line of JSON. Sections and fields are passed through to the page
// untouched; the parts the Go side reasons about are typed.
type coreEnvelope struct {
	Reader   string                     `json:"reader"`
	V        int                        `json:"v"`
	OK       bool                       `json:"ok"`
	TookMs   int64                      `json:"took_ms"`
	Sections []json.RawMessage          `json:"sections,omitempty"`
	Fields   map[string]json.RawMessage `json:"fields,omitempty"`
	Graph    *coreGraphPart             `json:"graph,omitempty"`
	Time     []coreTimeBound            `json:"time,omitempty"`
	Facts    map[string]json.RawMessage `json:"facts,omitempty"`
	Notes    []string                   `json:"notes,omitempty"`
	Errors   []string                   `json:"errors,omitempty"`
}

type coreGraphPart struct {
	Nodes []coreNode `json:"nodes"`
	Edges []coreEdge `json:"edges"`
}

type coreNode struct {
	ID    string `json:"id"`
	Kind  string `json:"kind,omitempty"`
	Label string `json:"label,omitempty"`
	Sub   string `json:"sub,omitempty"`
	LWP   int64  `json:"lwp,omitempty"`
	Doing string `json:"doing,omitempty"`
	// State is what the node itself is doing when it waits on nothing: "running" (on a CPU, or
	// the command the main thread executes) or "idle" (a session between statements, holding
	// what others want). Empty when the reader cannot tell.
	State    string   `json:"state,omitempty"`
	Evidence []string `json:"evidence,omitempty"` // filled by the merge: the readers that named it
}

type coreEdge struct {
	From   string   `json:"from"`
	To     string   `json:"to"`
	Kind   string   `json:"kind"`
	Object string   `json:"object,omitempty"`
	SinceS *float64 `json:"since_s"`
	// SinceSMax is an upper bound on how long it has waited, when only a range is known.
	SinceSMax *float64 `json:"since_s_max,omitempty"`
	Evidence  string   `json:"evidence,omitempty"`
	// Via is the object node a waiter's edge pointed at before it was collapsed onto the holder.
	Via string `json:"via,omitempty"`
	// Fallback marks a wait whose holder the reader could not name (postgres.activity's Lock waits):
	// it is dropped where another reader gave the same waiter an edge of the same kind.
	Fallback bool `json:"fallback,omitempty"`
}

type coreTimeBound struct {
	Bound  string `json:"bound"` // lower | upper | point
	TS     string `json:"ts"`
	Source string `json:"source,omitempty"`
	Reader string `json:"evidence,omitempty"` // the reader it came from, filled by the merge
	// Inferred: worked out, not read as a wall-clock time (Galera's monotonic clock aligned to
	// UTC). SetAside: such a bound that a read one contradicts, left out of "now".
	Inferred bool `json:"inferred,omitempty"`
	SetAside bool `json:"set_aside,omitempty"`
}

// coreRoot is one root of the merged graph.
type coreRoot struct {
	ID       string     `json:"id"`
	Label    string     `json:"label,omitempty"`
	Kind     string     `json:"kind,omitempty"`
	Behind   int        `json:"behind"`              // distinct nodes waiting on it, transitively
	Direct   int        `json:"direct"`              // distinct nodes waiting on it directly
	LongestS *float64   `json:"longest_s,omitempty"` // the longest wait among those behind it, or its own
	WaitsOn  []coreEdge `json:"waits_on,omitempty"`  // what it waits on outside the process (disk, peer, client)
	Holds    []string   `json:"holds,omitempty"`     // objects it holds that others wait for
	Cycle    []string   `json:"cycle,omitempty"`     // set when this root is a deadlock: every member
	Evidence []string   `json:"evidence,omitempty"`
}

// coreWaits is GET …/waits.
type coreWaits struct {
	Nodes   []coreNode  `json:"nodes"`
	Edges   []coreEdge  `json:"edges"`
	Holds   []coreEdge  `json:"holds"`
	Roots   []coreRoot  `json:"roots"`
	Cycles  [][]string  `json:"cycles"`
	Filters coreFilters `json:"filters"`
	Sources []string    `json:"sources"` // the readers whose graph went into this
	Total   int         `json:"total"`   // nodes in the graph
	Idle    int         `json:"idle"`    // nodes with no wait edge in or out
	byID    map[string]*coreNode
}

type coreFilters struct {
	Kinds     []string `json:"kinds"`     // edge kinds present
	NodeKinds []string `json:"nodeKinds"` // node kinds present
}

// coreExternalKinds are node kinds outside the process: a wait on one ends the chain.
var coreExternalKinds = map[string]bool{"file": true, "disk": true, "peer": true, "client": true}

func coreNodeKindOf(n coreNode) string {
	if n.Kind != "" {
		return n.Kind
	}
	if i := strings.IndexByte(n.ID, ':'); i > 0 {
		k := n.ID[:i]
		if k == "obj" {
			return "object"
		}
		return k
	}
	return ""
}

// parseCoreEnvelope finds the reader's line in gdb's console output, which carries library-load
// chatter, warnings and anything the script printed besides. The last line naming this reader
// wins; anything after the JSON value on that line is ignored.
func parseCoreEnvelope(out, rid string) (*coreEnvelope, json.RawMessage, error) {
	tag := "<<DBCANVAS " + rid + ">>"
	lines := strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		k := strings.Index(lines[i], tag)
		if k < 0 {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(lines[i][k+len(tag):]))
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, nil, fmt.Errorf("%s printed its line but the JSON does not parse: %v", rid, err)
		}
		var env coreEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, nil, fmt.Errorf("%s: envelope: %v", rid, err)
		}
		if env.Reader == "" {
			env.Reader = rid
		}
		return &env, raw, nil
	}
	// Say what gdb said instead: a Python traceback's last line is the useful one.
	var tail []string
	for i := len(lines) - 1; i >= 0 && len(tail) < 4; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			tail = append([]string{t}, tail...)
		}
	}
	msg := fmt.Sprintf("%s printed no <<DBCANVAS %s>> line", rid, rid)
	if len(tail) > 0 {
		msg += ": " + strings.Join(tail, " | ")
	}
	return nil, nil, fmt.Errorf("%s", msg)
}

// mergeCoreWaits joins every envelope's graph. envs are taken in the order given (callers pass them
// sorted by reader id, so the result does not depend on which finished first).
func mergeCoreWaits(envs []*coreEnvelope) *coreWaits {
	w := &coreWaits{byID: map[string]*coreNode{}, Nodes: []coreNode{}, Edges: []coreEdge{}, Holds: []coreEdge{}, Roots: []coreRoot{}, Cycles: [][]string{}, Sources: []string{}}
	var order []string
	addNode := func(n coreNode, ev string) {
		if n.ID == "" {
			return
		}
		cur := w.byID[n.ID]
		if cur == nil {
			c := n
			c.Kind = coreNodeKindOf(n)
			c.Evidence = nil
			w.byID[n.ID] = &c
			order = append(order, n.ID)
			cur = &c
		} else {
			if cur.Label == "" {
				cur.Label = n.Label
			}
			if cur.Sub == "" {
				cur.Sub = n.Sub
			}
			if cur.LWP == 0 {
				cur.LWP = n.LWP
			}
			if cur.Doing == "" {
				cur.Doing = n.Doing
			}
			if cur.State == "" {
				cur.State = n.State
			}
			if cur.Kind == "" {
				cur.Kind = coreNodeKindOf(n)
			}
		}
		if ev != "" && !containsStr(cur.Evidence, ev) {
			cur.Evidence = append(cur.Evidence, ev)
		}
	}
	// One server thread is one node: mysql.threadmap's lwp_session says thread:<lwp> and
	// session:<id> are the same (B1: the binlog leader was two roots, conn 19 and LWP 34141).
	alias := coreThreadAliases(envs)
	ren := func(id string) string {
		if a, ok := alias[id]; ok {
			return a
		}
		return id
	}
	type ekey struct{ from, to, kind string }
	edges := map[ekey]*coreEdge{}
	var eorder []ekey
	var holds []coreEdge
	for _, env := range envs {
		if env == nil || env.Graph == nil {
			continue
		}
		w.Sources = append(w.Sources, env.Reader)
		for _, n := range env.Graph.Nodes {
			if a, ok := alias[n.ID]; ok {
				if n.LWP == 0 {
					if l, err := strconv.ParseInt(strings.TrimPrefix(n.ID, "thread:"), 10, 64); err == nil {
						n.LWP = l
					}
				}
				n.ID, n.Kind, n.Label = a, "session", ""
			}
			addNode(n, env.Reader)
		}
		for _, e := range env.Graph.Edges {
			if e.From == "" || e.To == "" {
				continue
			}
			if f, t := ren(e.From), ren(e.To); f != e.From || t != e.To {
				if f == t {
					continue // a thread waiting on its own session: one node now
				}
				e.From, e.To = f, t
			}
			if e.Evidence == "" {
				e.Evidence = env.Reader
			}
			// An edge may name a node no reader described: it still exists.
			addNode(coreNode{ID: e.From}, "")
			addNode(coreNode{ID: e.To}, "")
			if e.Kind == "holds" {
				holds = append(holds, e)
				continue
			}
			k := ekey{e.From, e.To, e.Kind}
			if cur := edges[k]; cur != nil {
				if e.SinceS != nil && (cur.SinceS == nil || *e.SinceS > *cur.SinceS) {
					cur.SinceS = e.SinceS
				}
				if e.SinceSMax != nil && (cur.SinceSMax == nil || *e.SinceSMax > *cur.SinceSMax) {
					cur.SinceSMax = e.SinceSMax
				}
				if cur.Object == "" {
					cur.Object = e.Object
				}
				continue
			}
			c := e
			edges[k] = &c
			eorder = append(eorder, k)
		}
	}
	// Fallback edges give way to a precise edge of the same kind from the same waiter.
	precise := map[[2]string]bool{}
	for _, k := range eorder {
		if !edges[k].Fallback {
			precise[[2]string{k.from, k.kind}] = true
		}
	}
	kept := eorder[:0]
	dropped := map[string]bool{}
	for _, k := range eorder {
		if edges[k].Fallback && precise[[2]string{k.from, k.kind}] {
			dropped[k.to] = true
			delete(edges, k)
			continue
		}
		kept = append(kept, k)
	}
	eorder = kept
	// Collapse object -> holder: a waiter on an object somebody holds waits on the holder.
	holders := map[string][]string{}
	for _, h := range holds {
		if !containsStr(holders[h.To], h.From) {
			holders[h.To] = append(holders[h.To], h.From)
		}
	}
	var out []coreEdge
	seen := map[ekey]bool{}
	for _, k := range eorder {
		e := *edges[k]
		hs := holders[e.To]
		if len(hs) == 0 {
			if !seen[k] {
				seen[k] = true
				out = append(out, e)
			}
			continue
		}
		for _, h := range hs {
			if h == e.From {
				continue // it holds what it waits for (re-entry): no edge to itself
			}
			c := e
			c.Via, c.To = e.To, h
			if c.Object == "" {
				if n := w.byID[e.To]; n != nil && n.Label != "" {
					c.Object = n.Label
				} else {
					c.Object = strings.TrimPrefix(e.To, "obj:")
				}
			}
			nk := ekey{c.From, c.To, c.Kind}
			if seen[nk] {
				continue
			}
			seen[nk] = true
			out = append(out, c)
		}
	}
	// Object nodes that were collapsed and are no longer the end of any edge are dropped.
	used := map[string]bool{}
	for _, e := range out {
		used[e.From], used[e.To] = true, true
	}
	for _, id := range order {
		n := w.byID[id]
		if n.Kind == "object" && (len(holders[id]) > 0 || dropped[id]) && !used[id] {
			delete(w.byID, id)
			continue
		}
		w.Nodes = append(w.Nodes, *n)
	}
	w.Edges = out
	if out == nil {
		w.Edges = []coreEdge{}
	}
	w.Holds = holds
	if w.Holds == nil {
		w.Holds = []coreEdge{}
	}
	w.computeRoots()
	w.Total = len(w.Nodes)
	for _, n := range w.Nodes {
		if !used[n.ID] {
			w.Idle++
		}
	}
	kinds, nkinds := map[string]bool{}, map[string]bool{}
	for _, e := range w.Edges {
		kinds[e.Kind] = true
	}
	for _, n := range w.Nodes {
		if n.Kind != "" {
			nkinds[n.Kind] = true
		}
	}
	w.Filters = coreFilters{Kinds: sortedBoolKeys(kinds), NodeKinds: sortedBoolKeys(nkinds)}
	return w
}

// computeRoots finds the roots, their behind counts and the deadlocks. Cycle-safe throughout.
func (w *coreWaits) computeRoots() {
	out := map[string][]coreEdge{} // waiter -> its edges
	in := map[string][]string{}    // waited-on -> distinct waiters
	for _, e := range w.Edges {
		// a wait known only as a range (InnoDB's sync array: 0.0 to 146 s) counts as long as it may
		// have lasted: with its lower bound 0.0 a root of 13 latch waiters was not "hung" (MySQL
		// re-test: "the wait graph has not been read yet" with every reader done)
		e.SinceS = coreEdgeLongest(e)
		out[e.From] = append(out[e.From], e)
		if !containsStr(in[e.To], e.From) {
			in[e.To] = append(in[e.To], e.From)
		}
	}
	external := func(id string) bool {
		n := w.byID[id]
		return n != nil && coreExternalKinds[n.Kind]
	}
	// behind: everything that reaches id by wait edges, and the longest wait among those edges.
	behind := func(start []string) (int, *float64) {
		seenN := map[string]bool{}
		for _, s := range start {
			seenN[s] = true
		}
		var longest *float64
		q := append([]string(nil), start...)
		count := 0
		for len(q) > 0 {
			id := q[0]
			q = q[1:]
			for _, wtr := range in[id] {
				for _, e := range out[wtr] {
					if e.To == id && e.SinceS != nil && (longest == nil || *e.SinceS > *longest) {
						v := *e.SinceS
						longest = &v
					}
				}
				if seenN[wtr] {
					continue
				}
				seenN[wtr] = true
				// What waits is counted; an object in the chain (Valkey's "keys q:1", which the
				// blocked clients wait on) is passed through, not counted (re-test V4-2: 3 BLPOP
				// clients and their 3 keys were "6 behind").
				if n := w.byID[wtr]; n == nil || coreNodeKindOf(*n) != "object" {
					count++
				}
				q = append(q, wtr)
			}
		}
		return count, longest
	}

	// Deadlocks: strongly connected components of more than one node (or a self-wait).
	sccs := coreSCCs(w.Nodes, out)
	inCycle := map[string]bool{}
	for _, c := range sccs {
		self := false
		if len(c) == 1 {
			for _, e := range out[c[0]] {
				if e.To == c[0] {
					self = true
				}
			}
		}
		if len(c) > 1 || self {
			sort.Strings(c)
			w.Cycles = append(w.Cycles, c)
			for _, id := range c {
				inCycle[id] = true
			}
		}
	}

	for _, n := range w.Nodes {
		id := n.ID
		if len(in[id]) == 0 || external(id) || inCycle[id] {
			continue
		}
		var ext []coreEdge
		inner := false
		for _, e := range out[id] {
			if external(e.To) {
				ext = append(ext, e)
			} else {
				inner = true
			}
		}
		if inner {
			continue
		}
		b, longest := behind([]string{id})
		for _, e := range ext {
			if e.SinceS != nil && (longest == nil || *e.SinceS > *longest) {
				v := *e.SinceS
				longest = &v
			}
		}
		var held []string
		for _, wtr := range in[id] {
			for _, e := range out[wtr] {
				if e.To == id && e.Via != "" && e.Object != "" && !containsStr(held, e.Object) {
					held = append(held, e.Object)
				}
			}
		}
		sort.Strings(held)
		w.Roots = append(w.Roots, coreRoot{ID: id, Label: n.Label, Kind: n.Kind, Behind: b, Direct: len(in[id]),
			LongestS: longest, WaitsOn: ext, Holds: held, Evidence: rootEvidence(id, in, out, ext)})
	}
	for _, c := range w.Cycles {
		b, longest := behind(c)
		direct := 0
		for _, id := range c {
			for _, wtr := range in[id] {
				if !containsStr(c, wtr) {
					direct++
				}
			}
		}
		n := w.byID[c[0]]
		var ev []string
		for _, id := range c {
			for _, e := range out[id] {
				if containsStr(c, e.To) && e.Evidence != "" && !containsStr(ev, e.Evidence) {
					ev = append(ev, e.Evidence)
				}
			}
		}
		w.Roots = append(w.Roots, coreRoot{ID: c[0], Label: n.Label, Kind: n.Kind, Behind: b, Direct: direct,
			LongestS: longest, Cycle: c, Evidence: ev})
	}
	sort.SliceStable(w.Roots, func(i, j int) bool {
		if w.Roots[i].Behind != w.Roots[j].Behind {
			return w.Roots[i].Behind > w.Roots[j].Behind
		}
		return w.Roots[i].ID < w.Roots[j].ID
	})
}

func rootEvidence(id string, in map[string][]string, out map[string][]coreEdge, ext []coreEdge) []string {
	var ev []string
	add := func(s string) {
		if s != "" && !containsStr(ev, s) {
			ev = append(ev, s)
		}
	}
	for _, e := range ext {
		add(e.Evidence)
	}
	for _, wtr := range in[id] {
		for _, e := range out[wtr] {
			if e.To == id {
				add(e.Evidence)
			}
		}
	}
	return ev
}

// coreSCCs is Tarjan's algorithm, iterative over nodes, recursive over depth (graphs here are
// thread-sized: hundreds to a few thousand nodes).
func coreSCCs(nodes []coreNode, out map[string][]coreEdge) [][]string {
	index := map[string]int{}
	low := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var res [][]string
	next := 0
	var strong func(v string)
	strong = func(v string) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true
		for _, e := range out[v] {
			wv := e.To
			if _, ok := index[wv]; !ok {
				strong(wv)
				if low[wv] < low[v] {
					low[v] = low[wv]
				}
			} else if onStack[wv] && index[wv] < low[v] {
				low[v] = index[wv]
			}
		}
		if low[v] == index[v] {
			var c []string
			for {
				x := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[x] = false
				c = append(c, x)
				if x == v {
					break
				}
			}
			res = append(res, c)
		}
	}
	for _, n := range nodes {
		if _, ok := index[n.ID]; !ok {
			strong(n.ID)
		}
	}
	return res
}

// coreThreadAliases maps thread:<lwp> to session:<id> from the readers' lwp_session facts.
func coreThreadAliases(envs []*coreEnvelope) map[string]string {
	out := map[string]string{}
	for _, e := range envs {
		if e == nil || len(e.Facts["threadmap"]) == 0 {
			continue
		}
		var tm struct {
			LWPSession map[string]json.Number `json:"lwp_session"`
		}
		if json.Unmarshal(e.Facts["threadmap"], &tm) != nil {
			continue
		}
		for l, id := range tm.LWPSession {
			if id.String() != "" {
				out["thread:"+l] = "session:" + id.String()
			}
		}
	}
	return out
}
