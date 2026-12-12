package main

// The statement behind a finding, and the index its shape asks for.
//
// The metrics count documents examined and cannot say by what. The slow-operation lines of
// the log, and the profiler's documents, can: over the span of a finding, the shape that
// examined the most is the statement. This file picks it, says how much of what the
// metrics counted it accounts for, and, where the shape is simple enough to read an index
// off, says which.

import (
	"fmt"
	"math"
	"regexp"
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
	// Source is "log" or "profiler".
	Source string `json:"source"`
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
	out := &fdStatement{Op: pick.Op, NS: pick.NS, Shape: pick.Shape, Plan: msPlanOf(*pick), Ops: pick.Ops, Millis: pick.Millis, MaxMs: pick.MaxMs,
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
	return out
}
