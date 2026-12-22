package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// corecompare.go — comparing two cores of one engine (spec section 10).
//
// GET /api/gdb/cores/{core}/compare?with={other} reads both cores' stored envelopes and says what
// changed between them, per reader that both have a result for: sessions and threads that
// appeared, went, or are still in the same wait (and for how long more); the roots of the wait
// graph that persisted (the same root in two cores taken seconds apart is strong evidence of a
// hang), appeared or resolved; engine positions (LSNs, GTID sets, Galera seqnos, WAL LSNs, oplog
// optimes, replication offsets) that advanced or stayed put; counters that moved, with their
// rate over the time between the cores, taken from the two cores' time bounds.
//
// The diff is pure (compareCores): the handler only resolves the two cores and hands their
// envelopes over. The earlier core is always "a": the two are swapped when `with` is the earlier.

type coreCompareSide struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	StackID  int64    `json:"stackId"`
	NodeID   string   `json:"nodeId"`
	Node     string   `json:"node,omitempty"`   // the analysis client's label
	Source   string   `json:"source,omitempty"` // the collected directory: the server it came from
	CoreDir  string   `json:"coreDir,omitempty"`
	Engine   string   `json:"engine"`
	Product  string   `json:"product,omitempty"`
	Version  string   `json:"version,omitempty"`
	BuildID  string   `json:"buildId,omitempty"`
	PID      int64    `json:"pid,omitempty"`
	At       string   `json:"at,omitempty"` // the best single time: the upper bound, else the lower
	NowLower string   `json:"now_lower,omitempty"`
	NowUpper string   `json:"now_upper,omitempty"`
	Readers  []string `json:"readers"`
}

type coreCompareLine struct {
	Text     string `json:"text"`
	Evidence string `json:"evidence,omitempty"` // a reader id; its changes are under readers[]
	Tone     string `json:"tone,omitempty"`     // bad | warn | ok | info
}

// coreChange is one thing that differs between the two cores in one reader's result.
type coreChange struct {
	// appeared | gone | still_waiting | wait_ended | new_wait | advanced | stuck | went_back |
	// moved | changed | ahead | behind | same | differs
	Kind     string   `json:"kind"`
	What     string   `json:"what"`              // session | thread | wait | position | counter | value
	Subject  string   `json:"subject"`           // a node id, or "<section> › <label>"
	Section  string   `json:"section,omitempty"` // the reader's section title
	Label    string   `json:"label"`
	A        any      `json:"a,omitempty"`
	B        any      `json:"b,omitempty"`
	Delta    *float64 `json:"delta,omitempty"`
	PerS     *float64 `json:"per_s,omitempty"`
	SinceA   *float64 `json:"since_a_s,omitempty"` // a wait's age in each core
	SinceB   *float64 `json:"since_b_s,omitempty"`
	Text     string   `json:"text"`
	Evidence string   `json:"evidence,omitempty"`
}

type coreCompareReader struct {
	ID      string       `json:"id"`
	Changes []coreChange `json:"changes"`
	More    int          `json:"more,omitempty"` // changes left out past the cap
}

type coreCompareRootSide struct {
	Behind   int      `json:"behind"`
	LongestS *float64 `json:"longest_s,omitempty"`
}

type coreCompareRoot struct {
	ID          string               `json:"id"`
	Label       string               `json:"label,omitempty"`
	A           *coreCompareRootSide `json:"a,omitempty"`
	B           *coreCompareRootSide `json:"b,omitempty"`
	Significant bool                 `json:"significant"`
	Deadlock    bool                 `json:"deadlock,omitempty"`
	Evidence    string               `json:"evidence,omitempty"`
	Text        string               `json:"text"`
}

type coreCompareRoots struct {
	Persisting []coreCompareRoot `json:"persisting"`
	New        []coreCompareRoot `json:"new"`
	Resolved   []coreCompareRoot `json:"resolved"`
}

type coreCompare struct {
	A           coreCompareSide     `json:"a"`
	B           coreCompareSide     `json:"b"`
	Swapped     bool                `json:"swapped,omitempty"` // `with` was the earlier core: it is a
	SameBuild   bool                `json:"sameBuild"`
	SameServer  bool                `json:"sameServer"`
	SameProcess bool                `json:"sameProcess"`
	BetweenS    *float64            `json:"between_s"`
	BetweenMinS *float64            `json:"between_min_s,omitempty"`
	BetweenMaxS *float64            `json:"between_max_s,omitempty"`
	Summary     []coreCompareLine   `json:"summary"`
	Readers     []coreCompareReader `json:"readers"`
	Roots       coreCompareRoots    `json:"roots"`
	OnlyA       []string            `json:"onlyA"` // readers with a result in one core only
	OnlyB       []string            `json:"onlyB"`
}

type coreCompareInput struct {
	Side coreCompareSide
	Envs []*coreEnvelope
}

// coreCompareCap is the most changes one reader lists; the rest are counted.
const coreCompareCap = 200

// compareCores is the pure diff.
func compareCores(a, b coreCompareInput) (*coreCompare, error) {
	a.Envs, b.Envs = coreEnvsNoRefs(a.Envs), coreEnvsNoRefs(b.Envs) // Reveal refs are not a change (corereaders_secrets.go)
	ea, eb := coreCompareEngine(a), coreCompareEngine(b)
	if ea != "" && eb != "" && ea != "any" && eb != "any" && ea != eb {
		return nil, fmt.Errorf("the cores are of different engines (%s and %s): only cores of one engine compare", ea, eb)
	}
	for _, s := range []*coreCompareInput{&a, &b} {
		ct := combineCoreTime(s.Envs)
		s.Side.NowLower, s.Side.NowUpper = ct.NowLower, ct.NowUpper
		s.Side.At = ct.NowUpper
		if s.Side.At == "" {
			s.Side.At = ct.NowLower
		}
		if s.Side.Source == "" {
			s.Side.Source = coreSourceOfDir(s.Side.CoreDir)
		}
		if s.Side.PID == 0 {
			s.Side.PID = coreProcessPID(s.Envs)
		}
		if s.Side.Engine == "" || s.Side.Engine == "any" {
			s.Side.Engine = coreCompareEngine(*s)
		}
		s.Side.Readers = []string{}
		for _, e := range s.Envs {
			if e != nil {
				s.Side.Readers = append(s.Side.Readers, e.Reader)
			}
		}
	}
	c := &coreCompare{Summary: []coreCompareLine{}, Readers: []coreCompareReader{}, OnlyA: []string{}, OnlyB: []string{},
		Roots: coreCompareRoots{Persisting: []coreCompareRoot{}, New: []coreCompareRoot{}, Resolved: []coreCompareRoot{}}}

	// The time between them, from their time bounds; the earlier is a.
	between, lo, hi := coreCompareBetween(a.Side, b.Side)
	if between != nil && *between < 0 {
		a, b = b, a
		c.Swapped = true
		between, lo, hi = coreCompareBetween(a.Side, b.Side)
	}
	c.A, c.B, c.BetweenS, c.BetweenMinS, c.BetweenMaxS = a.Side, b.Side, between, lo, hi
	c.SameBuild = a.Side.BuildID != "" && a.Side.BuildID == b.Side.BuildID
	switch {
	case a.Side.CoreDir != "" && b.Side.CoreDir != "":
		c.SameServer = a.Side.CoreDir == b.Side.CoreDir
	default:
		c.SameServer = a.Side.StackID == b.Side.StackID && a.Side.NodeID == b.Side.NodeID
	}
	c.SameProcess = c.SameServer && (a.Side.PID == 0 || b.Side.PID == 0 || a.Side.PID == b.Side.PID)

	// Readers both have results for.
	byA, byB := map[string]*coreEnvelope{}, map[string]*coreEnvelope{}
	for _, e := range a.Envs {
		if e != nil {
			byA[e.Reader] = e
		}
	}
	for _, e := range b.Envs {
		if e != nil {
			byB[e.Reader] = e
		}
	}
	var common []string
	for id := range byA {
		if byB[id] != nil {
			common = append(common, id)
		} else {
			c.OnlyA = append(c.OnlyA, id)
		}
	}
	for id := range byB {
		if byA[id] == nil {
			c.OnlyB = append(c.OnlyB, id)
		}
	}
	sort.Strings(common)
	sort.Strings(c.OnlyA)
	sort.Strings(c.OnlyB)
	commonA, commonB := make([]*coreEnvelope, 0, len(common)), make([]*coreEnvelope, 0, len(common))
	for _, id := range common {
		commonA, commonB = append(commonA, byA[id]), append(commonB, byB[id])
	}

	changes := map[string][]coreChange{}
	add := func(rid string, ch coreChange) {
		if rid == "" {
			rid = "waits"
		}
		ch.Evidence = rid
		changes[rid] = append(changes[rid], ch)
	}

	// The context first: what the two are, and how far apart.
	c.Summary = append(c.Summary, coreCompareContext(c)...)
	if len(common) == 0 {
		c.Summary = append(c.Summary, coreCompareLine{Tone: "warn",
			Text: "No reader has a result in both cores: run the same readers on both (Read everything on each core's Overview) and compare again."})
		return c, nil
	}

	// Sessions, threads and their waits, and the roots: only within one process. Ids name
	// different sessions after a restart, and on another server they are another server's.
	var still, newWaits, ended, appeared, gone int
	var longest *coreChange
	if c.SameProcess {
		wa, wb := mergeCoreWaits(commonA), mergeCoreWaits(commonB)
		appeared, gone = coreCompareNodes(wa, wb, add)
		var stillList []coreChange
		stillList, newWaits, ended = coreCompareWaits(wa, wb, between, add)
		still = len(stillList)
		for i := range stillList {
			if longest == nil || coreF(stillList[i].SinceB) > coreF(longest.SinceB) {
				longest = &stillList[i]
			}
		}
		c.Roots = coreCompareRootsOf(wa, wb, between)
	}

	// Positions, counters and values from each reader's key-value sections and facts.
	for _, id := range common {
		for _, ch := range coreCompareValues(byA[id], byB[id], between, c.SameServer) {
			add(id, ch)
		}
	}

	// Per reader, in reader order, capped.
	ids := make([]string, 0, len(changes))
	for id := range changes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		list := changes[id]
		sort.SliceStable(list, func(i, j int) bool { return coreChangeRank(list[i]) < coreChangeRank(list[j]) })
		r := coreCompareReader{ID: id, Changes: list}
		if len(list) > coreCompareCap {
			r.Changes, r.More = list[:coreCompareCap], len(list)-coreCompareCap
		}
		c.Readers = append(c.Readers, r)
	}

	// The summary: roots, waits, positions, counters, sessions, in that order.
	c.Summary = append(c.Summary, coreCompareRootLines(c)...)
	if c.SameProcess && still > 0 && longest != nil {
		t := fmt.Sprintf("%d %s still in the same wait", still, coreThreadsWord(still))
		if between != nil {
			t += fmt.Sprintf(" %s later", coreSecs(*between))
		}
		t += "; the longest: " + longest.Text
		c.Summary = append(c.Summary, coreCompareLine{Text: t, Evidence: longest.Evidence, Tone: "warn"})
	}
	if c.SameProcess && (newWaits > 0 || ended > 0) {
		c.Summary = append(c.Summary, coreCompareLine{Text: fmt.Sprintf("%d %s began and %d ended between the cores.",
			newWaits, coreWord(newWaits, "new wait", "new waits"), ended), Evidence: coreFirstEvidence(changes, "new_wait", "wait_ended")})
	}
	c.Summary = append(c.Summary, coreComparePositionLines(c, changes)...)
	if c.SameProcess && (appeared > 0 || gone > 0) {
		c.Summary = append(c.Summary, coreCompareLine{Text: fmt.Sprintf("%d %s appeared and %d went between the cores.",
			appeared, coreWord(appeared, "session or thread", "sessions or threads"), gone), Evidence: coreFirstEvidence(changes, "appeared", "gone")})
	}
	if len(c.OnlyA)+len(c.OnlyB) > 0 {
		var parts []string
		if len(c.OnlyA) > 0 {
			parts = append(parts, fmt.Sprintf("only the earlier core has %s", strings.Join(coreClip(c.OnlyA, 4), ", ")))
		}
		if len(c.OnlyB) > 0 {
			parts = append(parts, fmt.Sprintf("only the later core has %s", strings.Join(coreClip(c.OnlyB, 4), ", ")))
		}
		c.Summary = append(c.Summary, coreCompareLine{Tone: "info",
			Text: "Compared on the " + strconv.Itoa(len(common)) + " readers both cores have results for; " + strings.Join(parts, "; ") + "."})
	}
	return c, nil
}

func coreCompareEngine(in coreCompareInput) string {
	if f := mergeCoreFacts(in.Envs)["engine"].str(); f != "" {
		return f
	}
	return in.Side.Engine
}

func coreProcessPID(envs []*coreEnvelope) int64 {
	var p struct {
		PID int64 `json:"pid"`
	}
	if mergeCoreFacts(envs)["process"].into(&p) {
		return p.PID
	}
	return 0
}

// coreCompareBetween: b's time minus a's, from the best single time of each; with both bounds
// on both, also the range it can be in.
func coreCompareBetween(a, b coreCompareSide) (between, lo, hi *float64) {
	ta, oka := coreParseTS(a.At)
	tb, okb := coreParseTS(b.At)
	if !oka || !okb {
		return nil, nil, nil
	}
	d := tb.Sub(ta).Seconds()
	between = &d
	al, ok1 := coreParseTS(a.NowLower)
	au, ok2 := coreParseTS(a.NowUpper)
	bl, ok3 := coreParseTS(b.NowLower)
	bu, ok4 := coreParseTS(b.NowUpper)
	if ok1 && ok2 && ok3 && ok4 {
		l, h := bl.Sub(au).Seconds(), bu.Sub(al).Seconds()
		if l < 0 && d >= 0 {
			l = 0
		}
		lo, hi = &l, &h
	}
	return
}

func coreParseTS(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

func coreCompareContext(c *coreCompare) []coreCompareLine {
	var out []coreCompareLine
	if c.BetweenS != nil {
		t := fmt.Sprintf("The later core, %s, was taken %s after %s", c.B.Name, coreSecs(*c.BetweenS), c.A.Name)
		if c.BetweenMinS != nil && c.BetweenMaxS != nil && *c.BetweenMaxS-*c.BetweenMinS >= 1 {
			t += fmt.Sprintf(" (between %s and %s, from their time bounds)", coreSecs(*c.BetweenMinS), coreSecs(*c.BetweenMaxS))
		} else {
			t += " (from their time bounds)"
		}
		out = append(out, coreCompareLine{Text: t + ".", Tone: "info", Evidence: coreTimeReader(c)})
	} else {
		out = append(out, coreCompareLine{Tone: "info",
			Text: "The time between the cores is not known: one of them has no time bound yet (any.process, the engine's time reader). Changes are listed without rates."})
	}
	if !c.SameServer {
		out = append(out, coreCompareLine{Tone: "info", Text: fmt.Sprintf("The cores are of different servers (%s and %s): sessions and waits are each server's own and are not matched; positions say which server is ahead.",
			coreOr(c.A.Source, c.A.Node), coreOr(c.B.Source, c.B.Node))})
	} else if !c.SameProcess {
		out = append(out, coreCompareLine{Tone: "warn", Evidence: "any.process", Text: fmt.Sprintf("The server restarted between the cores (pid %d, then %d): sessions and waits are not matched across a restart.", c.A.PID, c.B.PID)})
	}
	if !c.SameBuild {
		if c.A.BuildID != "" && c.B.BuildID != "" {
			out = append(out, coreCompareLine{Tone: "warn", Text: fmt.Sprintf("The builds differ (%s and %s): values compare, but a reader may read a field one build has and the other has not.",
				coreOr(c.A.Version, coreShortBuild(c.A.BuildID)), coreOr(c.B.Version, coreShortBuild(c.B.BuildID)))})
		} else {
			out = append(out, coreCompareLine{Tone: "info", Text: "The build of one core is not known: they may be of different builds."})
		}
	}
	return out
}

func coreTimeReader(c *coreCompare) string {
	for _, rid := range c.B.Readers {
		if strings.HasSuffix(rid, ".time") || strings.HasSuffix(rid, ".now") {
			return rid
		}
	}
	return ""
}

// ---------------------------------------------------------------- sessions, waits, roots

func coreIsActor(n coreNode) bool {
	k := coreNodeKindOf(n)
	return k != "" && k != "object" && !coreExternalKinds[k]
}

func coreActorWord(id string) string {
	if strings.HasPrefix(id, "thread:") {
		return "thread"
	}
	return "session"
}

func cmpNodeName(n *coreNode, id string) string {
	if n != nil && n.Label != "" {
		return n.Label
	}
	return id
}

// coreCompareNodes: sessions and threads that appeared in b or are gone from it.
func coreCompareNodes(wa, wb *coreWaits, add func(string, coreChange)) (appeared, gone int) {
	for _, n := range wb.Nodes {
		if !coreIsActor(n) || wa.byID[n.ID] != nil {
			continue
		}
		appeared++
		add(coreFirst(n.Evidence), coreChange{Kind: "appeared", What: coreActorWord(n.ID), Subject: n.ID, Label: cmpNodeName(&n, n.ID), B: coreOr(n.Sub, n.Doing),
			Text: cmpNodeName(&n, n.ID) + " appeared" + coreSuffix(coreOr(n.Doing, n.Sub))})
	}
	for _, n := range wa.Nodes {
		if !coreIsActor(n) || wb.byID[n.ID] != nil {
			continue
		}
		gone++
		add(coreFirst(n.Evidence), coreChange{Kind: "gone", What: coreActorWord(n.ID), Subject: n.ID, Label: cmpNodeName(&n, n.ID), A: coreOr(n.Sub, n.Doing),
			Text: cmpNodeName(&n, n.ID) + " is gone" + coreSuffix(coreOr(n.Doing, n.Sub))})
	}
	return
}

func coreWaitWhat(e coreEdge, w *coreWaits) string {
	to := cmpNodeName(w.byID[e.To], e.To)
	obj := e.Object
	if obj == "" {
		obj = e.Kind
	}
	return fmt.Sprintf("%s (on %s)", obj, to)
}

// coreCompareWaits: waits matched by waiter, kind and what they wait on; then by waiter and kind
// (the holder changed).
func coreCompareWaits(wa, wb *coreWaits, between *float64, add func(string, coreChange)) (still []coreChange, newWaits, ended int) {
	key := func(e coreEdge) string { return e.From + "\x00" + e.Kind + "\x00" + e.To }
	loose := func(e coreEdge) string { return e.From + "\x00" + e.Kind }
	inA := map[string]coreEdge{}
	looseA := map[string][]coreEdge{}
	for _, e := range wa.Edges {
		inA[key(e)] = e
		looseA[loose(e)] = append(looseA[loose(e)], e)
	}
	// An object's edge (Valkey: the keys blocked clients wait on, "served only by the main
	// thread") is how the graph links the waits, not a session's wait: the clients' own edges are
	// compared (re-test V4-2: "keys q:1 still waits on served only by the main thread…").
	isObject := func(w *coreWaits, id string) bool {
		n := w.byID[id]
		return (n != nil && coreNodeKindOf(*n) == "object") || (n == nil && strings.HasPrefix(id, "obj:"))
	}
	usedA := map[string]bool{}
	for _, eb := range wb.Edges {
		if isObject(wb, eb.From) {
			continue
		}
		ea, ok := inA[key(eb)]
		if !ok {
			for _, x := range looseA[loose(eb)] {
				if !usedA[key(x)] {
					if _, exact := coreFindEdge(wb.Edges, key(x), key); !exact {
						ea, ok = x, true
						break
					}
				}
			}
		}
		waiter := cmpNodeName(wb.byID[eb.From], eb.From)
		if ok {
			usedA[key(ea)] = true
			// A wait whose age went down is a new wait of the same kind (it ended and began again).
			if ea.SinceS != nil && eb.SinceS != nil && *eb.SinceS+1 < *ea.SinceS {
				newWaits++
				add(eb.Evidence, coreChange{Kind: "new_wait", What: "wait", Subject: eb.From, Label: waiter, A: coreWaitWhat(ea, wa), B: coreWaitWhat(eb, wb),
					SinceA: ea.SinceS, SinceB: eb.SinceS,
					Text: fmt.Sprintf("%s waits on %s again: %s then, %s now (a new wait of the same kind)", waiter, coreWaitWhat(eb, wb), coreSecsP(ea.SinceS), coreSecsP(eb.SinceS))})
				continue
			}
			t := fmt.Sprintf("%s still waits on %s", waiter, coreWaitWhat(eb, wb))
			if ea.To != eb.To {
				t = fmt.Sprintf("%s still waits for %s, now on %s (was %s)", waiter, coreOr(eb.Object, eb.Kind),
					cmpNodeName(wb.byID[eb.To], eb.To), cmpNodeName(wa.byID[ea.To], ea.To))
			}
			if between != nil {
				t += " " + coreSecs(*between) + " later"
			}
			if ea.SinceS != nil && eb.SinceS != nil {
				t += fmt.Sprintf(": %s, then %s", coreSecs(*ea.SinceS), coreSecs(*eb.SinceS))
			} else if eb.SinceS != nil {
				t += fmt.Sprintf(": %s by the later core", coreSecs(*eb.SinceS))
			}
			ch := coreChange{Kind: "still_waiting", What: "wait", Subject: eb.From, Label: waiter, A: coreWaitWhat(ea, wa), B: coreWaitWhat(eb, wb),
				SinceA: ea.SinceS, SinceB: eb.SinceS, Text: t}
			if ea.SinceS != nil && eb.SinceS != nil {
				d := *eb.SinceS - *ea.SinceS
				ch.Delta = &d
			}
			add(eb.Evidence, ch)
			ch.Evidence = coreOr(eb.Evidence, "waits")
			still = append(still, ch)
			continue
		}
		newWaits++
		add(eb.Evidence, coreChange{Kind: "new_wait", What: "wait", Subject: eb.From, Label: waiter, B: coreWaitWhat(eb, wb), SinceB: eb.SinceS,
			Text: fmt.Sprintf("%s began waiting on %s%s", waiter, coreWaitWhat(eb, wb), coreSinceText(eb.SinceS))})
	}
	for _, ea := range wa.Edges {
		if usedA[key(ea)] || isObject(wa, ea.From) {
			continue
		}
		waiter := cmpNodeName(wa.byID[ea.From], ea.From)
		if wb.byID[ea.From] == nil {
			continue // the waiter is gone: said once, as gone
		}
		ended++
		add(ea.Evidence, coreChange{Kind: "wait_ended", What: "wait", Subject: ea.From, Label: waiter, A: coreWaitWhat(ea, wa), SinceA: ea.SinceS,
			Text: fmt.Sprintf("%s no longer waits on %s%s", waiter, coreWaitWhat(ea, wa), coreSinceText(ea.SinceS))})
	}
	return
}

func coreFindEdge(es []coreEdge, k string, key func(coreEdge) string) (coreEdge, bool) {
	for _, e := range es {
		if key(e) == k {
			return e, true
		}
	}
	return coreEdge{}, false
}

func coreSinceText(s *float64) string {
	if s == nil {
		return ""
	}
	return " (" + coreSecs(*s) + ")"
}

func coreCompareRootsOf(wa, wb *coreWaits, between *float64) coreCompareRoots {
	out := coreCompareRoots{Persisting: []coreCompareRoot{}, New: []coreCompareRoot{}, Resolved: []coreCompareRoot{}}
	ra := map[string]coreRoot{}
	for _, r := range wa.Roots {
		ra[r.ID] = r
	}
	rb := map[string]coreRoot{}
	for _, r := range wb.Roots {
		rb[r.ID] = r
	}
	side := func(r coreRoot) *coreCompareRootSide {
		return &coreCompareRootSide{Behind: r.Behind, LongestS: r.LongestS}
	}
	name := func(r coreRoot) string { return coreOr(r.Label, r.ID) }
	for _, r := range wb.Roots {
		x := coreCompareRoot{ID: r.ID, Label: name(r), B: side(r), Significant: coreSignificant(r), Deadlock: len(r.Cycle) > 0, Evidence: coreFirst(r.Evidence)}
		if p, ok := ra[r.ID]; ok {
			x.A = side(p)
			x.Significant = x.Significant || coreSignificant(p)
			x.Text = fmt.Sprintf("%s: %d behind it, then %d", name(r), p.Behind, r.Behind)
			if p.LongestS != nil && r.LongestS != nil {
				x.Text += fmt.Sprintf("; the longest wait %s, then %s", coreSecs(*p.LongestS), coreSecs(*r.LongestS))
			}
			out.Persisting = append(out.Persisting, x)
			continue
		}
		x.Text = fmt.Sprintf("%s: %d behind it", name(r), r.Behind)
		if r.LongestS != nil {
			x.Text += ", the longest for " + coreSecs(*r.LongestS)
		}
		out.New = append(out.New, x)
	}
	for _, r := range wa.Roots {
		if _, ok := rb[r.ID]; ok {
			continue
		}
		x := coreCompareRoot{ID: r.ID, Label: name(r), A: side(r), Significant: coreSignificant(r), Deadlock: len(r.Cycle) > 0, Evidence: coreFirst(r.Evidence),
			Text: fmt.Sprintf("%s: %d behind it in the earlier core, none in the later", name(r), r.Behind)}
		if wb.byID[r.ID] == nil {
			x.Text = fmt.Sprintf("%s: %d behind it in the earlier core; it is gone from the later", name(r), r.Behind)
		}
		out.Resolved = append(out.Resolved, x)
	}
	bySig := func(l []coreCompareRoot) {
		sort.SliceStable(l, func(i, j int) bool {
			if l[i].Significant != l[j].Significant {
				return l[i].Significant
			}
			bi, bj := 0, 0
			if l[i].B != nil {
				bi = l[i].B.Behind
			} else if l[i].A != nil {
				bi = l[i].A.Behind
			}
			if l[j].B != nil {
				bj = l[j].B.Behind
			} else if l[j].A != nil {
				bj = l[j].A.Behind
			}
			return bi > bj
		})
	}
	bySig(out.Persisting)
	bySig(out.New)
	bySig(out.Resolved)
	return out
}

func coreCompareRootLines(c *coreCompare) []coreCompareLine {
	var out []coreCompareLine
	nPersist := 0
	for _, r := range c.Roots.Persisting {
		if !r.Significant {
			continue
		}
		nPersist++
		if nPersist > 3 {
			break
		}
		t := fmt.Sprintf("The same root persists: %s, with %d behind it then and %d now", r.Label, r.A.Behind, r.B.Behind)
		if c.BetweenS != nil {
			t += ", " + coreSecs(*c.BetweenS) + " later"
		}
		if r.Deadlock {
			t += "; it is a deadlock in both cores"
		}
		out = append(out, coreCompareLine{Text: t + ": strong evidence of a hang.", Evidence: r.Evidence, Tone: "bad"})
	}
	if n := len(c.Roots.Persisting) - nPersist; n > 0 && nPersist > 0 {
		out = append(out, coreCompareLine{Text: fmt.Sprintf("%d smaller %s persist as well.", n, coreWord(n, "root", "roots"))})
	} else if nPersist == 0 && len(c.Roots.Persisting) > 0 {
		r := c.Roots.Persisting[0]
		out = append(out, coreCompareLine{Text: fmt.Sprintf("%d %s of the wait graph persist, none with much behind it (the largest: %s, %d then and %d now).",
			len(c.Roots.Persisting), coreWord(len(c.Roots.Persisting), "root", "roots"), r.Label, r.A.Behind, r.B.Behind), Evidence: r.Evidence})
	}
	for i, r := range c.Roots.New {
		if i >= 2 {
			out = append(out, coreCompareLine{Text: fmt.Sprintf("%d more new roots.", len(c.Roots.New)-2)})
			break
		}
		tone := ""
		if r.Significant {
			tone = "warn"
		}
		out = append(out, coreCompareLine{Text: "A new root in the later core: " + r.Text + ".", Evidence: r.Evidence, Tone: tone})
	}
	for i, r := range c.Roots.Resolved {
		if i >= 2 {
			out = append(out, coreCompareLine{Text: fmt.Sprintf("%d more roots resolved.", len(c.Roots.Resolved)-2)})
			break
		}
		out = append(out, coreCompareLine{Text: "Resolved: " + r.Text + ".", Evidence: r.Evidence, Tone: "ok"})
	}
	return out
}

// ---------------------------------------------------------------- positions, counters, values

// corePositionLabel: what names a position in a log or a stream, which advances while the
// server works and stays put while it does not.
var corePositionLabel = regexp.MustCompile(`(?i)(\blsn\b|_lsn\b|lsn\)|\blsn |gtid|seqno|\boffset\b|_offset\b|repl_offset|optime|op ?time|\bposition\b|_pos\b|\bpos\b|insert position|written \(|flushed \(|act_id|last applied|last committed|commit point|nextxid|executed)`)

// Values that do not move in a running server whatever it does: an offset into a structure (the
// TLS offset mysql.threadmap reads), what a value was at start, a configured id. Unchanged between
// two cores they say nothing, so they are not listed as "unchanged" (PXC re-test 4).
var coreConstantLabel = regexp.MustCompile(`(?i)(\btls\b|tls[ _]offset|at[ _]start(up)?\b|on[ _]start\b|\binitial\b|start(ing)?[ _]position)`)

// Membership positions (a Galera view, its id and members): unchanged on a healthy node that kept
// its view, so "nothing moved" there is said in a neutral tone, never as hang evidence.
var coreViewLabel = regexp.MustCompile(`(?i)(conf(iguration)?[ _]id|\bview\b|members?\b|cluster size|\bstatus\b)`)

// A clock's offset from another (mysql.time's "Wall − steady offset"): it moves with NTP and the
// moment it was read, and says nothing of the server. Not a position, though it says "offset".
var coreClockOffsetLabel = regexp.MustCompile(`(?i)((wall|steady|realtime|monotonic|boottime|clock)[^,;]*offset|offset[^,;]*(clock|wall|steady))`)

// Values that change between any two cores and say nothing: addresses and clocks.
// Valkey's cached clocks (server.ustime, mstime, unixtime, cmd_time_snapshot, lruclock) are
// clocks too (re-test V4-1).
var coreNoiseLabel = regexp.MustCompile(`(?i)(address|pointer|\bptr\b|uptime|\bnow\b|clock|monotonic|took|elapsed|seconds ago|_ago\b|\bago\b|last heard|time since|\b(us|ms|unix)time\b|time_snapshot)`)

var (
	corePGLSN    = regexp.MustCompile(`^([0-9A-Fa-f]{1,8})/([0-9A-Fa-f]{1,8})\b`)
	coreGTIDSet  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}(:[0-9-]+)+`)
	coreLeadNum  = regexp.MustCompile(`^-?\d+(\.\d+)?`)
	coreHexOnly  = regexp.MustCompile(`^0x[0-9a-fA-F]+$`)
	coreTitleCnt = regexp.MustCompile(`\s*\(\d+\)\s*$`)
)

type coreVal struct {
	num   float64
	isNum bool
	text  string
	raw   any
}

// coreParseVal reads a section value: a number; a PostgreSQL LSN (hi/lo hex); a GTID set (the
// count of transactions in it); a leading number followed by words ("123 (45 bytes not written)");
// otherwise text.
func coreParseVal(v any) (coreVal, bool) {
	switch x := v.(type) {
	case nil:
		return coreVal{}, false
	case float64:
		return coreVal{num: x, isNum: true, text: strconv.FormatFloat(x, 'f', -1, 64), raw: x}, true
	case bool:
		return coreVal{text: strconv.FormatBool(x), raw: x}, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return coreVal{}, false
		}
		if m := corePGLSN.FindStringSubmatch(s); m != nil {
			hi, _ := strconv.ParseUint(m[1], 16, 64)
			lo, _ := strconv.ParseUint(m[2], 16, 64)
			return coreVal{num: float64(hi<<32 | lo), isNum: true, text: s, raw: s}, true
		}
		if coreGTIDSet.MatchString(s) {
			if n, ok := coreGTIDCount(s); ok {
				return coreVal{num: float64(n), isNum: true, text: s, raw: s}, true
			}
		}
		if m := coreLeadNum.FindString(s); m != "" {
			rest := s[len(m):]
			if rest == "" || rest[0] == ' ' || rest[0] == '(' || rest[0] == '%' || rest[0] == ',' {
				if f, err := strconv.ParseFloat(m, 64); err == nil {
					return coreVal{num: f, isNum: true, text: s, raw: s}, true
				}
			}
		}
		return coreVal{text: s, raw: s}, true
	}
	b, _ := json.Marshal(v)
	return coreVal{text: string(b), raw: v}, len(b) > 0
}

// coreGTIDCount counts the transactions in a GTID set: uuid:1-100:105,uuid2:1-5 → 101+5.
func coreGTIDCount(s string) (int64, bool) {
	var n int64
	for _, part := range strings.Split(strings.ReplaceAll(s, "\n", ""), ",") {
		f := strings.Split(strings.TrimSpace(part), ":")
		if len(f) < 2 {
			return 0, false
		}
		for _, iv := range f[1:] {
			if iv == "" || (iv[0] < '0' || iv[0] > '9') {
				continue // a tag (8.4's uuid:tag:1-5)
			}
			lo, hi, ok := strings.Cut(iv, "-")
			a, err := strconv.ParseInt(lo, 10, 64)
			if err != nil {
				return 0, false
			}
			b := a
			if ok {
				if b, err = strconv.ParseInt(hi, 10, 64); err != nil {
					return 0, false
				}
			}
			n += b - a + 1
		}
	}
	return n, true
}

type coreKVItem struct {
	section, label string
	val            coreVal
}

// coreKVItems: every read or inferred key-value item of an envelope, then its facts' scalar
// leaves (two levels deep), keyed by section and label.
func coreKVItems(e *coreEnvelope) (map[string]coreKVItem, []string) {
	out := map[string]coreKVItem{}
	var order []string
	put := func(it coreKVItem) {
		k := it.section + " › " + it.label
		if _, ok := out[k]; ok {
			return
		}
		out[k] = it
		order = append(order, k)
	}
	for _, raw := range e.Sections {
		var s struct {
			Title string `json:"title"`
			Kind  string `json:"kind"`
			Items []struct {
				Label string `json:"label"`
				Value any    `json:"value"`
				State string `json:"state"`
			} `json:"items"`
		}
		if json.Unmarshal(raw, &s) != nil || s.Kind != "kv" {
			continue
		}
		title := coreTitleCnt.ReplaceAllString(s.Title, "")
		for _, it := range s.Items {
			if it.State == "absent" || it.Label == "" {
				continue
			}
			if v, ok := coreParseVal(it.Value); ok {
				put(coreKVItem{section: title, label: it.Label, val: v})
			}
		}
	}
	keys := make([]string, 0, len(e.Facts))
	for k := range e.Facts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if coreSkipFact[k] {
			continue
		}
		var v any
		if json.Unmarshal(e.Facts[k], &v) != nil {
			continue
		}
		coreFactLeaves(k, v, 0, func(p string, x any) {
			if cv, ok := coreParseVal(x); ok {
				put(coreKVItem{section: "facts", label: p, val: cv})
			}
		})
	}
	return out, order
}

var coreSkipFact = map[string]bool{"engine": true, "version": true, "needs": true, "types": true, "signal": true, "process": true,
	"writer": true, "assertion": true, "kind_hint": true, "arch": true, "clock": true, "synthesized_threads": true, "tiles": true, "live": true}

func coreFactLeaves(p string, v any, depth int, f func(string, any)) {
	switch x := v.(type) {
	case map[string]any:
		if depth >= 2 {
			return
		}
		ks := make([]string, 0, len(x))
		for k := range x {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			coreFactLeaves(p+"."+k, x[k], depth+1, f)
		}
	case []any:
		return
	default:
		f(p, v)
	}
}

// coreValKey: what makes two values the same value (a fact's 51200000 and a section's
// "51200000 (0 bytes not written)").
func coreValKey(v coreVal) string {
	if v.isNum {
		return strconv.FormatFloat(v.num, 'g', -1, 64)
	}
	return v.text
}

// coreCompareValues: the reader's positions, counters and values, a against b. sameServer says
// whether a change is progress over time (advanced, moved) or a difference between servers
// (ahead, behind, differs).
func coreCompareValues(ea, eb *coreEnvelope, between *float64, sameServer bool) []coreChange {
	ia, _ := coreKVItems(ea)
	ib, order := coreKVItems(eb)
	var out []coreChange
	seen := map[string]bool{} // "a|b" value pairs said already (a fact that repeats a section's item)
	rate := func(d float64) *float64 {
		if !sameServer || between == nil || *between < 0.5 {
			return nil
		}
		r := d / *between
		return &r
	}
	for _, k := range order {
		b := ib[k]
		a, ok := ia[k]
		if !ok {
			continue
		}
		pair := coreValKey(a.val) + "\x00" + coreValKey(b.val)
		if b.section == "facts" && seen[pair] {
			continue
		}
		seen[pair] = true
		if coreClockOffsetLabel.MatchString(b.label) {
			continue // a clock, or the offset between two: not compared (MySQL re-test 4, C-3)
		}
		isPos := corePositionLabel.MatchString(b.label) || corePositionLabel.MatchString(b.section)
		if !isPos && coreNoiseLabel.MatchString(b.label) {
			continue
		}
		if a.val.text == b.val.text && coreConstantLabel.MatchString(b.label) {
			continue // a constant: unchanged says nothing
		}
		if !isPos && (coreHexOnly.MatchString(a.val.text) || coreHexOnly.MatchString(b.val.text)) {
			continue
		}
		label := b.label
		sec := b.section
		ch := coreChange{Subject: k, Section: sec, Label: label, A: a.val.raw, B: b.val.raw}
		name := label
		if a.val.isNum && b.val.isNum {
			d := b.val.num - a.val.num
			if isPos {
				ch.What = "position"
				switch {
				case !sameServer && d > 0:
					ch.Kind, ch.Delta = "ahead", &d
					ch.Text = fmt.Sprintf("%s: the later core's server is ahead by %s (%s against %s)", name, coreNum(d), b.val.text, a.val.text)
				case !sameServer && d < 0:
					ch.Kind, ch.Delta = "behind", &d
					ch.Text = fmt.Sprintf("%s: the later core's server is behind by %s (%s against %s)", name, coreNum(-d), b.val.text, a.val.text)
				case !sameServer:
					ch.Kind = "same"
					ch.Text = fmt.Sprintf("%s: the same on both servers (%s)", name, b.val.text)
				case d > 0:
					ch.Kind, ch.Delta, ch.PerS = "advanced", &d, rate(d)
					ch.Text = fmt.Sprintf("%s advanced by %s (%s → %s%s)", name, coreNum(d), a.val.text, b.val.text, coreRateText(ch.PerS))
				case d < 0:
					ch.Kind, ch.Delta = "went_back", &d
					ch.Text = fmt.Sprintf("%s went back by %s (%s → %s): a restart, or another log", name, coreNum(-d), a.val.text, b.val.text)
				default:
					ch.Kind = "stuck"
					ch.Text = fmt.Sprintf("%s unchanged at %s", name, b.val.text)
				}
				out = append(out, ch)
				continue
			}
			if d == 0 {
				continue
			}
			ch.What, ch.Delta = "counter", &d
			if sameServer {
				ch.Kind, ch.PerS = "moved", rate(d)
				verb := "grew"
				if d < 0 {
					verb = "fell"
				}
				ch.Text = fmt.Sprintf("%s %s from %s to %s (%s%s%s)", name, verb, a.val.text, b.val.text, coreSign(d), coreNum(math.Abs(d)), coreRateText(ch.PerS))
			} else {
				ch.Kind = "differs"
				ch.Text = fmt.Sprintf("%s: %s against %s", name, b.val.text, a.val.text)
			}
			out = append(out, ch)
			continue
		}
		if a.val.text == b.val.text {
			if isPos {
				ch.What, ch.Kind = "position", "stuck"
				if !sameServer {
					ch.Kind = "same"
				}
				ch.Text = fmt.Sprintf("%s unchanged at %s", name, coreClipText(b.val.text, 80))
				out = append(out, ch)
			}
			continue
		}
		ch.What, ch.Kind = "value", "changed"
		if isPos {
			ch.What, ch.Kind = "position", "advanced"
		}
		if !sameServer {
			ch.Kind = "differs"
		}
		ch.Text = fmt.Sprintf("%s: %s → %s", name, coreClipText(a.val.text, 80), coreClipText(b.val.text, 80))
		out = append(out, ch)
	}
	return out
}

func coreComparePositionLines(c *coreCompare, changes map[string][]coreChange) []coreCompareLine {
	var out []coreCompareLine
	ids := make([]string, 0, len(changes))
	for id := range changes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var counters []coreChange
	for _, id := range ids {
		var adv, stuck, other []coreChange
		for _, ch := range changes[id] {
			switch {
			case ch.What == "position" && (ch.Kind == "advanced" || ch.Kind == "went_back"):
				adv = append(adv, ch)
			case ch.What == "position" && ch.Kind == "stuck":
				stuck = append(stuck, ch)
			case ch.What == "position":
				other = append(other, ch)
			case ch.What == "counter" && ch.Kind == "moved":
				counters = append(counters, ch)
			}
		}
		switch {
		case len(adv) == 0 && len(stuck) > 0:
			// Hang evidence only when a progress position stood still; a view that stayed the
			// same (a healthy member) is said in a neutral tone.
			tone := "info"
			for _, ch := range stuck {
				if id != "galera.view" && !coreViewLabel.MatchString(ch.Label) {
					tone = "bad"
				}
			}
			text := fmt.Sprintf("Nothing moved between the two in %s: %s.", id, coreJoinTexts(stuck, 3))
			if tone == "info" {
				text = fmt.Sprintf("Unchanged between the two in %s: %s.", id, coreJoinTexts(stuck, 3))
			}
			out = append(out, coreCompareLine{Evidence: id, Tone: tone, Text: text})
		case len(adv) > 0:
			t := fmt.Sprintf("In %s, %s", id, coreJoinTexts(adv, 2))
			if len(stuck) > 0 {
				t += "; " + coreJoinTexts(stuck, 2)
			}
			out = append(out, coreCompareLine{Evidence: id, Text: t + "."})
		case len(other) > 0:
			out = append(out, coreCompareLine{Evidence: id, Text: fmt.Sprintf("In %s, %s.", id, coreJoinTexts(other, 3))})
		}
	}
	// History list length is the counter a hang is read from; then the counters that moved most.
	sort.SliceStable(counters, func(i, j int) bool {
		hi, hj := strings.Contains(strings.ToLower(counters[i].Label), "history"), strings.Contains(strings.ToLower(counters[j].Label), "history")
		if hi != hj {
			return hi
		}
		return math.Abs(coreF(counters[i].Delta)) > math.Abs(coreF(counters[j].Delta))
	})
	// One counter read by several readers (History list length from mysql.innodb, the server's
	// status and the InnoDB metrics) is one counter (MySQL re-test 4, C-1).
	seenCounter := map[string]bool{}
	uniq := counters[:0]
	for _, ch := range counters {
		k := coreCounterKey(ch.Label)
		if seenCounter[k] {
			continue
		}
		seenCounter[k] = true
		uniq = append(uniq, ch)
	}
	counters = uniq
	if len(counters) > 0 {
		show := counters
		if len(show) > 3 {
			show = show[:3]
		}
		t := fmt.Sprintf("%d %s moved", len(counters), coreWord(len(counters), "counter", "counters"))
		if len(show) < len(counters) {
			t += fmt.Sprintf(", the %d that moved most", len(show)) // the count and the list agree (re-test V4-1)
		}
		parts := make([]string, 0, len(show))
		for _, ch := range show {
			parts = append(parts, ch.Text)
		}
		out = append(out, coreCompareLine{Evidence: show[0].Evidence, Text: t + ": " + strings.Join(parts, "; ") + "."})
	}
	return out
}

// coreCounterKey is a counter's label as one name: the last part of a fact path, without a
// parenthesised source, case, underscores and punctuation ("History list length (trx_sys)",
// "innodb.history_list_length" and "History list length" are one).
func coreCounterKey(label string) string {
	l := strings.ToLower(label)
	if i := strings.LastIndex(l, "."); i >= 0 && !strings.Contains(l[i:], " ") {
		l = l[i+1:]
	}
	if i := strings.Index(l, "("); i > 0 {
		l = l[:i]
	}
	return strings.Join(strings.FieldsFunc(l, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// ---------------------------------------------------------------- words

func coreChangeRank(c coreChange) int {
	switch c.Kind {
	case "still_waiting":
		return 0
	case "stuck", "went_back":
		return 1
	case "advanced", "ahead", "behind", "same":
		return 2
	case "new_wait", "wait_ended":
		return 3
	case "moved", "differs":
		return 4
	case "changed":
		return 5
	}
	return 6
}

func coreSecs(s float64) string {
	a := math.Abs(s)
	switch {
	case a < 10:
		return strconv.FormatFloat(math.Round(s*10)/10, 'f', -1, 64) + " s"
	case a < 600:
		return strconv.FormatFloat(math.Round(s), 'f', -1, 64) + " s"
	case a < 7200:
		return strconv.FormatFloat(math.Round(s/6)/10, 'f', -1, 64) + " min"
	}
	return strconv.FormatFloat(math.Round(s/360)/10, 'f', -1, 64) + " h"
}

func coreSecsP(s *float64) string {
	if s == nil {
		return "?"
	}
	return coreSecs(*s)
}

func coreNum(x float64) string {
	if x == math.Trunc(x) && math.Abs(x) < 1e18 {
		return strconv.FormatInt(int64(x), 10)
	}
	return strconv.FormatFloat(x, 'f', 2, 64)
}

func coreSign(d float64) string {
	if d < 0 {
		return "−"
	}
	return "+"
}

func coreRateText(r *float64) string {
	if r == nil {
		return ""
	}
	a := math.Abs(*r)
	if a >= 100 {
		return fmt.Sprintf(", %s/s", coreNum(math.Round(*r)))
	}
	return fmt.Sprintf(", %s/s", strconv.FormatFloat(math.Round(*r*100)/100, 'f', -1, 64))
}

func coreF(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func coreOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func coreFirst(l []string) string {
	if len(l) > 0 {
		return l[0]
	}
	return ""
}

func coreSuffix(s string) string {
	if s == "" {
		return ""
	}
	return " (" + coreClipText(s, 80) + ")"
}

func coreClipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func coreClip(l []string, n int) []string {
	if len(l) <= n {
		return l
	}
	return append(append([]string{}, l[:n]...), fmt.Sprintf("%d more", len(l)-n))
}

func coreWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func coreThreadsWord(n int) string {
	if n == 1 {
		return "session or thread is"
	}
	return "sessions or threads are"
}

func coreShortBuild(b string) string {
	if len(b) > 12 {
		return "build " + b[:12]
	}
	return "build " + b
}

func coreJoinTexts(l []coreChange, n int) string {
	parts := []string{}
	for i, ch := range l {
		if i >= n {
			parts = append(parts, fmt.Sprintf("%d more", len(l)-n))
			break
		}
		parts = append(parts, ch.Text)
	}
	return strings.Join(parts, "; ")
}

func coreFirstEvidence(changes map[string][]coreChange, kinds ...string) string {
	best, n := "", 0
	for id, l := range changes {
		k := 0
		for _, ch := range l {
			for _, want := range kinds {
				if ch.Kind == want {
					k++
				}
			}
		}
		if k > n || (k == n && k > 0 && id < best) {
			best, n = id, k
		}
	}
	return best
}

// ---------------------------------------------------------------- HTTP

// GET /api/gdb/cores/{core}/compare?with={other}
func (a *App) handleCoreCompare(w http.ResponseWriter, r *http.Request) {
	with := strings.TrimSpace(r.URL.Query().Get("with"))
	if with == "" {
		writeErr(w, http.StatusBadRequest, "with= names the other core: <stackId>~<nodeId>~<core file>")
		return
	}
	ida, err := parseCoreID(r.PathValue("core"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	idb, err := parseCoreID(with)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "with: "+err.Error())
		return
	}
	if ida.String() == idb.String() {
		writeErr(w, http.StatusBadRequest, "a core is compared with another core, not with itself")
		return
	}
	tgtA, csA, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	r.SetPathValue("core", idb.String())
	tgtB, csB, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	in := func(t gdbTarget, cs *coreRunState) coreCompareInput {
		return coreCompareInput{Envs: cs.envelopes(), Side: coreCompareSide{ID: cs.id.String(), Name: cs.id.Core, StackID: t.StackID, NodeID: t.NodeID,
			Node: t.Label, CoreDir: t.CoreDir, Source: coreSourceOfDir(t.CoreDir), Engine: coreEngineOf(t.Product), Product: t.Product,
			Version: t.Version, BuildID: t.BuildID}}
	}
	cmp, err := compareCores(in(tgtA, csA), in(tgtB, csB))
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cmp)
}

// coreSourceOfDir: a collected core's directory is <root>/dbcanvas/<stack>-<host>/cores; the
// <stack>-<host> part names the server it came from.
func coreSourceOfDir(dir string) string {
	if dir == "" {
		return ""
	}
	d := path.Clean(dir)
	if path.Base(d) == "cores" {
		d = path.Dir(d)
	}
	return path.Base(d)
}
