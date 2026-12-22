package main

// The statement behind a finding, and the index its shape asks for.
//
// The metrics count documents examined and cannot say by what. The slow-operation lines of
// the log, and the profiler's documents, can: over the span of a finding, the shape that
// examined the most is the statement. This file picks it, says how much of what the
// metrics counted it accounts for, and, where the shape is simple enough to read an index
// off, says which.

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// fdStatement is one statement shape a finding is put down to.
type fdStatement struct {
	Op       string `json:"op"`
	NS       string `json:"ns"`
	Shape    string `json:"shape"`
	Plan     string `json:"plan,omitempty"`
	Ops      int    `json:"ops"`
	Millis   int64  `json:"millis"`
	MaxMs    int64  `json:"maxMs"`
	Docs     int64  `json:"docsExamined"`
	Returned int64  `json:"returned"`
	// Sentence is what it did, in words; Index an index its filter could use, where one
	// can be read off the shape; Advice what to do with it.
	Sentence string `json:"sentence"`
	Index    string `json:"index,omitempty"`
	Advice   string `json:"advice,omitempty"`
	// IndexNote is what the collection's indexes on the running node say of Index.
	IndexNote string `json:"indexNote,omitempty"`
	// Source is "log" or "profiler".
	Source string `json:"source"`
	// Sample is the slowest run's command, with its values (cut when long).
	Sample string `json:"sample,omitempty"`
}

// shNode is a parsed shape: an object (keys, vals), a list, or a literal's place.
type shNode struct {
	keys []string
	vals []*shNode
	list []*shNode
	kind byte // 'o' object, 'l' list, '?' literal
}

func (n *shNode) get(key string) *shNode {
	if n == nil || n.kind != 'o' {
		return nil
	}
	for i, k := range n.keys {
		if k == key {
			return n.vals[i]
		}
	}
	return nil
}

// shParse reads a shape as lsShapeString writes it. A truncated or unfamiliar shape gives
// nil: no advice is better than advice from half a filter.
func shParse(s string) *shNode {
	p := &shParser{s: s}
	n := p.value()
	if p.bad || n == nil || strings.TrimSpace(p.s[p.i:]) != "" {
		return nil
	}
	return n
}

type shParser struct {
	s   string
	i   int
	bad bool
}

func (p *shParser) skip() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == ',') {
		p.i++
	}
}

func (p *shParser) value() *shNode {
	p.skip()
	if p.i >= len(p.s) {
		p.bad = true
		return nil
	}
	switch p.s[p.i] {
	case '?':
		p.i++
		return &shNode{kind: '?'}
	case '{':
		p.i++
		n := &shNode{kind: 'o'}
		for {
			p.skip()
			if p.i >= len(p.s) {
				p.bad = true
				return nil
			}
			if p.s[p.i] == '}' {
				p.i++
				return n
			}
			j := strings.Index(p.s[p.i:], ": ")
			if j <= 0 {
				p.bad = true
				return nil
			}
			key := p.s[p.i : p.i+j]
			if strings.ContainsAny(key, "{}[]") {
				p.bad = true
				return nil
			}
			p.i += j + 2
			v := p.value()
			if p.bad {
				return nil
			}
			n.keys, n.vals = append(n.keys, key), append(n.vals, v)
		}
	case '[':
		p.i++
		n := &shNode{kind: 'l'}
		for {
			p.skip()
			if p.i >= len(p.s) {
				p.bad = true
				return nil
			}
			if p.s[p.i] == ']' {
				p.i++
				return n
			}
			v := p.value()
			if p.bad {
				return nil
			}
			n.list = append(n.list, v)
		}
	}
	p.bad = true
	return nil
}

// msFilterOf finds a statement's filter and sort in its shape.
func msFilterOf(op string, root *shNode) (filter, sortBy *shNode) {
	if root == nil {
		return nil, nil
	}
	op = strings.TrimPrefix(op, "getMore:")
	if pl := root.get("pipeline"); pl != nil && pl.kind == 'l' {
		for i, st := range pl.list {
			if m := st.get("$match"); m != nil && filter == nil && i == 0 {
				filter = m
				continue
			}
			if s := st.get("$sort"); s != nil && i <= 1 {
				sortBy = s
			}
			break
		}
		return filter, sortBy
	}
	for _, k := range []string{"filter", "query", "q"} {
		if f := root.get(k); f != nil && f.kind == 'o' {
			filter = f
			break
		}
	}
	if s := root.get("sort"); s != nil && s.kind == 'o' {
		sortBy = s
	}
	return filter, sortBy
}

var (
	shRangeOps = map[string]bool{"$gt": true, "$gte": true, "$lt": true, "$lte": true}
	shEqOps    = map[string]bool{"$eq": true, "$in": true}
)

// msIndexFor reads an index off a filter and a sort: the fields matched exactly, then the
// sort, then the ranges. ok is false when the filter has a part an index cannot simply
// serve ($or, $expr, a regular expression, a negation), and then nothing is advised.
func msIndexFor(filter, sortBy *shNode) (fields []string, ok bool) {
	var eq, rng []string
	simple := true
	var walk func(n *shNode)
	walk = func(n *shNode) {
		if n == nil || n.kind != 'o' {
			return
		}
		for i, k := range n.keys {
			v := n.vals[i]
			if strings.HasPrefix(k, "$") {
				if k == "$and" && v.kind == 'l' {
					for _, e := range v.list {
						walk(e)
					}
					continue
				}
				if k == "$comment" {
					continue
				}
				simple = false
				continue
			}
			switch {
			case v.kind == '?':
				eq = append(eq, k)
			case v.kind == 'l':
				simple = false
			default:
				ops, isEq, isRange := 0, true, true
				for _, o := range v.keys {
					if strings.HasPrefix(o, "$") {
						ops++
						isEq = isEq && shEqOps[o]
						isRange = isRange && shRangeOps[o]
					}
				}
				switch {
				case ops == 0:
					eq = append(eq, k) // an embedded document matched whole
				case ops != len(v.keys):
					simple = false
				case isEq:
					eq = append(eq, k)
				case isRange:
					rng = append(rng, k)
				default:
					simple = false
				}
			}
		}
	}
	walk(filter)
	if !simple {
		return nil, false
	}
	seen := map[string]bool{}
	add := func(ks []string) {
		for _, k := range ks {
			if !seen[k] {
				seen[k] = true
				fields = append(fields, k)
			}
		}
	}
	add(eq)
	if sortBy != nil {
		add(sortBy.keys)
	}
	add(rng)
	return fields, len(fields) > 0 && len(fields) <= 6
}

func msIndexSpec(fields []string) string {
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = f + ": 1"
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

var msBuildKey = regexp.MustCompile(`key: \{([^{}]*)\}`)

// msPlanOf is a shape's commonest plan.
func msPlanOf(s lsSlowShape) string {
	if len(s.Plans) == 0 {
		return ""
	}
	return s.Plans[0].Name
}

func msTimes(n int) string {
	if n == 1 {
		return "once"
	}
	if n < 10000 {
		return fmt.Sprintf("%d times", n)
	}
	return fgNum(float64(n)) + " times"
}

// msWhat names an operation and where it ran: "find on shop.orders", or "update commands
// on the database shop" for a line that names only the database.
func msWhat(op, ns string) string {
	if db, ok := strings.CutSuffix(ns, ".$cmd"); ok {
		return op + " commands on the database " + db
	}
	return op + " on " + ns
}

func msShare(part, whole float64) string {
	if whole <= 0 || math.IsNaN(whole) || part <= 0 {
		return ""
	}
	p := part / whole * 100
	switch {
	case p >= 99.5:
		return "all"
	case p > 100:
		return ""
	case p >= 10:
		return fmt.Sprintf("%.0f%%", p)
	case p >= 1:
		return fmt.Sprintf("%.1f%%", p)
	}
	return ""
}

func msUserNS(ns string) bool {
	return ns != "" && !strings.HasPrefix(ns, "local.") && !strings.HasPrefix(ns, "config.")
}

// msTimeWords says what most of a shape's time went on, when one part is most of it.
func msTimeWords(t *msTimeSplit) string {
	if t == nil || t.Total < 500 {
		return ""
	}
	parts := []struct {
		v    float64
		what string
	}{
		{t.WriteConcern, "waiting for other members to acknowledge the writes (the write concern). Their lag, their disks and the network to them are the usual reason; a primary too starved to send them its oplog is the other"},
		{t.Queued, "queued for admission: the server was already running as many operations as it lets in"},
		{t.Locks, "waiting for locks other operations held"},
		{t.Cache, "evicting from a cache too full of changes before it could go on"},
		{t.Disk, "reading from disk: what it needed was not in the cache"},
		{t.CPU, "on the CPU: work done each run, documents examined and sorted"},
	}
	best := 0
	for i := range parts {
		if parts[i].v > parts[best].v {
			best = i
		}
	}
	share := parts[best].v / t.Total
	if share < 0.5 {
		return ""
	}
	q := "Most"
	if share >= 0.9 {
		q = "Nearly all"
	}
	return fmt.Sprintf(" %s of its time (%.0f%%) was %s.", q, share*100, parts[best].what)
}

// msStatementFor picks, from the slow operations recorded over a finding's span, the
// shape the finding is about. counted is what the metrics counted of the same measure
// over the span (NaN when they do not count it).
func msStatementFor(rule string, st lsMongoStats, counted float64, source string) *fdStatement {
	var pick *lsSlowShape
	best := 0.0
	measure := func(s *lsSlowShape) float64 {
		switch rule {
		case "scan":
			if !msUserNS(s.NS) {
				return 0
			}
			return float64(s.Docs)
		case "cache-read":
			if !msUserNS(s.NS) {
				return 0
			}
			return float64(s.Bytes)
		case "conflicts":
			if s.Conflicts > 0 {
				return 1e15 + float64(s.Conflicts)
			}
			if strings.HasPrefix(s.Op, "update") || strings.HasPrefix(s.Op, "delete") || s.Op == "remove" || s.Op == "findAndModify" || s.Op == "insert" {
				return float64(s.Millis)
			}
			return 0
		case "index-build":
			if s.Op == "createIndexes" {
				return float64(s.MaxMs)
			}
			return 0
		case "sort-spill":
			return float64(s.Spilled)
		}
		return float64(s.Millis)
	}
	for i := range st.Digest {
		s := &st.Digest[i]
		if s.Internal {
			continue
		}
		if m := measure(s); m > best {
			best, pick = m, s
		}
	}
	if pick == nil {
		return nil
	}
	out := &fdStatement{Sample: pick.Sample, Op: pick.Op, NS: pick.NS, Shape: pick.Shape, Plan: msPlanOf(*pick), Ops: pick.Ops, Millis: pick.Millis, MaxMs: pick.MaxMs,
		Docs: pick.Docs, Returned: pick.Returned, Source: source}
	what := msWhat(pick.Op, pick.NS)
	from := "The log names the statement"
	if source == "profiler" {
		from = "The profiler names the statement"
	}
	switch rule {
	case "scan":
		// One shape has to be most of it to be "the" statement.
		if float64(pick.Docs) < 0.5*float64(st.Docs) || pick.Docs < 10000 {
			return nil
		}
		out.Sentence = fmt.Sprintf("%s: %s ran %s in this span, examined %s documents and returned %s", from, what, msTimes(pick.Ops), fgNum(float64(pick.Docs)), fgNum(float64(pick.Returned)))
		if pick.Collscans > 0 {
			out.Sentence += ", by a collection scan"
		} else if out.Plan != "" {
			out.Sentence += ", by the plan " + out.Plan
		}
		out.Sentence += "."
		if sh := msShare(float64(pick.Docs), counted); sh != "" {
			out.Sentence += " That is " + sh + " of the documents the server examined in the span."
		}
		if pick.Collscans > 0 {
			filter, sortBy := msFilterOf(pick.Op, shParse(pick.Shape))
			if fields, ok := msIndexFor(filter, sortBy); ok {
				out.Index = msIndexSpec(fields)
				out.Advice = "No index serves its filter. One on " + out.Index + " on " + pick.NS + " (fields matched exactly first, then the sort, then ranges) would let it read only what matches. Look at the collection's indexes first: one that begins with the same fields may only need extending, and a range that takes in most of the collection gains nothing from an index."
			} else {
				out.Advice = "No index serves its filter, and the filter is not one an index can be read off (an $or, an expression, a pattern or a negation). Statements of this span shows it whole."
			}
		} else {
			out.Advice = "It used an index and still read " + fgNum(float64(pick.Docs)/math.Max(1, float64(pick.Returned))) + " documents for each one returned: the index does not narrow this filter enough."
		}
	case "cache-read":
		if float64(pick.Bytes) < 0.5*float64(st.Bytes) || pick.Bytes < 64<<20 {
			return nil
		}
		out.Sentence = fmt.Sprintf("%s: %s ran %s in this span and read %s from disk", from, what, msTimes(pick.Ops), fgBytes(float64(pick.Bytes)))
		if sh := msShare(float64(pick.Bytes), counted); sh != "" {
			out.Sentence += ", " + sh + " of what was read into the cache"
		}
		out.Sentence += "."
	case "conflicts":
		if pick.Conflicts > 0 {
			out.Sentence = fmt.Sprintf("%s: %s ran %s in this span and met %s write conflicts.", from, what, msTimes(pick.Ops), fgNum(float64(pick.Conflicts)))
		} else {
			out.Sentence = fmt.Sprintf("The slow writes recorded in this span are mostly %s: %s, %s in all, the longest %s.", what, msTimes(pick.Ops), fgMs(float64(pick.Millis)), fgMs(float64(pick.MaxMs)))
		}
	case "index-build":
		key := ""
		if m := msBuildKey.FindStringSubmatch(pick.Shape); m != nil {
			key = strings.ReplaceAll(m[1], ": ?", "")
		}
		out.Sentence = "The log names the build: createIndexes on " + pick.NS
		if key != "" {
			out.Sentence += ", key { " + key + " }"
		}
		out.Sentence += ", " + fgMs(float64(pick.MaxMs)) + "."
	case "sort-spill":
		out.Sentence = fmt.Sprintf("%s: %s, %s of its %s runs sorted on disk.", from, what, fgNum(float64(pick.Spilled)), fgNum(float64(pick.Ops)))
	default:
		if pick.Millis < 1000 || float64(pick.Millis) < 0.3*float64(st.Millis) {
			return nil
		}
		out.Sentence = fmt.Sprintf("The slow operations recorded in this span are mostly one statement: %s ran %s, %s in all, the longest %s", what, msTimes(pick.Ops), fgMs(float64(pick.Millis)), fgMs(float64(pick.MaxMs)))
		if sh := msShare(float64(pick.Millis), float64(st.Millis)); sh != "" {
			out.Sentence += " (" + sh + " of the recorded time)"
		}
		out.Sentence += "."
	}
	if out.Sentence != "" && rule != "index-build" {
		out.Sentence += msTimeWords(pick.Time)
	}
	return out
}

// ---------------------------------------------------------------------------------------
// Where a statement's time went, and how it ran over the span.

// msTimeSplit is a shape's time, summed over its executions, in milliseconds, by what the
// server says each operation spent it on. The parts come from different counters and can
// overlap a little (a read from disk is also time not on the CPU); Other is what none of
// them accounts for, and Scaled says the parts added up to more than the whole and were
// scaled down to it.
type msTimeSplit struct {
	Total        float64 `json:"total"`
	Queued       float64 `json:"queued"`       // waiting for admission (ingress and execution)
	Locks        float64 `json:"locks"`        // waiting to acquire locks
	WriteConcern float64 `json:"writeConcern"` // waiting for the write concern
	Cache        float64 `json:"cache"`        // evicting from the cache itself before it could go on
	Storage      float64 `json:"storage"`      // other storage-engine waits
	Disk         float64 `json:"disk"`         // reading data from disk
	Planning     float64 `json:"planning"`
	CPU          float64 `json:"cpu"`
	Other        float64 `json:"other"`
	Scaled       bool    `json:"scaled,omitempty"`
	// CPUKnown is false when the server does not report cpuNanos (before 7.0, or not
	// on Linux): Other then holds the CPU time too.
	CPUKnown bool `json:"cpuKnown"`
}

// msRun is the executions of a shape that fell in one slice of the span: how many, the
// slowest, and the plan the slowest used.
type msRun struct {
	T     float64 `json:"t"`
	Ops   int     `json:"ops"`
	MaxMs int64   `json:"maxMs"`
	AvgMs float64 `json:"avgMs"`
	Plan  int     `json:"plan"` // index into PlanSpans, -1 for none
}

// msPlanSpan is one plan a shape ran with, and over what stretch.
type msPlanSpan struct {
	Plan   string  `json:"plan"`
	First  float64 `json:"first"`
	Last   float64 `json:"last"`
	Ops    int     `json:"ops"`
	Millis int64   `json:"millis"`
	Docs   int64   `json:"docsExamined"`
}

func msMicros(raw []byte, path ...string) float64 {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0
	}
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return 0
		}
		v = m[p]
	}
	f, _ := v.(float64)
	return f
}

// msLockWait sums timeAcquiringMicros over every lock of an operation.
func msLockWait(raw []byte) float64 {
	var locks map[string]struct {
		Acq map[string]float64 `json:"timeAcquiringMicros"`
	}
	if json.Unmarshal(raw, &locks) != nil {
		return 0
	}
	t := 0.0
	for _, l := range locks {
		for _, v := range l.Acq {
			t += v
		}
	}
	return t
}

const msRunSlices = 120

// msEnrich adds to each shape of a digest where its time went, the plans it ran with and
// when, and its executions over the span. recs are the records the digest was made from.
func msEnrich(recs []lsMongoRecord, st *lsMongoStats, from, to float64) {
	if len(st.Digest) == 0 {
		return
	}
	idx := map[string]int{}
	for i := range st.Digest {
		idx[st.Digest[i].Key] = i
	}
	type acc struct {
		t      msTimeSplit
		plans  map[string]*msPlanSpan
		order  []string
		slices map[int]*msRun
		sums   map[int]float64
	}
	accs := make([]*acc, len(st.Digest))
	width := (to - from) / msRunSlices
	for _, r := range recs {
		if r.ID != 51803 {
			continue
		}
		ns := r.str("ns")
		op, shape, _, _ := lsMongoShape(r)
		i, ok := idx[ns+"|"+op+"|"+shape]
		if !ok {
			continue
		}
		a := accs[i]
		if a == nil {
			a = &acc{plans: map[string]*msPlanSpan{}, slices: map[int]*msRun{}, sums: map[int]float64{}}
			accs[i] = a
		}
		dur, _ := r.num("durationMillis")
		a.t.Total += float64(dur)
		if q, ok := r.Attr["queues"]; ok {
			a.t.Queued += (msMicros(q, "ingress", "totalTimeQueuedMicros") + msMicros(q, "execution", "totalTimeQueuedMicros")) / 1000
		}
		if l, ok := r.Attr["locks"]; ok {
			a.t.Locks += msLockWait(l) / 1000
		}
		if w, ok := r.num("waitForWriteConcernDurationMillis"); ok {
			a.t.WriteConcern += float64(w)
		}
		if s, ok := r.Attr["storage"]; ok {
			a.t.Cache += msMicros(s, "timeWaitingMicros", "cacheMandatoryMicros") / 1000
			a.t.Storage += msMicros(s, "timeWaitingMicros", "storageEngineMicros") / 1000
			a.t.Disk += msMicros(s, "data", "timeReadingMicros") / 1000
		}
		if p, ok := r.num("planningTimeMicros"); ok {
			a.t.Planning += float64(p) / 1000
		}
		if c, ok := r.num("cpuNanos"); ok {
			a.t.CPU += float64(c) / 1e6
			a.t.CPUKnown = true
		}
		plan := r.str("planSummary")
		pi := -1
		if plan != "" {
			ps := a.plans[plan]
			if ps == nil {
				ps = &msPlanSpan{Plan: plan, First: r.TS}
				a.plans[plan] = ps
				a.order = append(a.order, plan)
			}
			ps.Ops++
			ps.Millis += dur
			if d, ok := r.num("docsExamined"); ok {
				ps.Docs += d
			}
			if r.TS < ps.First {
				ps.First = r.TS
			}
			if r.TS > ps.Last {
				ps.Last = r.TS
			}
			for k, name := range a.order {
				if name == plan {
					pi = k
				}
			}
		}
		if width > 0 {
			k := int((r.TS - from) / width)
			k = max(0, min(msRunSlices-1, k))
			sl := a.slices[k]
			if sl == nil {
				sl = &msRun{T: from + (float64(k)+0.5)*width, Plan: -1}
				a.slices[k] = sl
			}
			sl.Ops++
			a.sums[k] += float64(dur)
			if dur >= sl.MaxMs {
				sl.MaxMs, sl.Plan = dur, pi
			}
		}
	}
	for i, a := range accs {
		if a == nil {
			continue
		}
		t := a.t
		parts := t.Queued + t.Locks + t.WriteConcern + t.Cache + t.Storage + t.Disk + t.Planning + t.CPU
		if parts > t.Total && parts > 0 {
			f := t.Total / parts
			t.Queued, t.Locks, t.WriteConcern, t.Cache, t.Storage, t.Disk, t.Planning, t.CPU = t.Queued*f, t.Locks*f, t.WriteConcern*f, t.Cache*f, t.Storage*f, t.Disk*f, t.Planning*f, t.CPU*f
			t.Scaled = parts > t.Total*1.05
			parts = t.Total
		}
		t.Other = math.Max(0, t.Total-parts)
		s := &st.Digest[i]
		s.Time = &t
		for _, name := range a.order {
			s.PlanSpans = append(s.PlanSpans, *a.plans[name])
		}
		keys := make([]int, 0, len(a.slices))
		for k := range a.slices {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		for _, k := range keys {
			sl := a.slices[k]
			sl.AvgMs = a.sums[k] / float64(sl.Ops)
			s.Runs = append(s.Runs, *sl)
		}
	}
}
