package main

// logsummary_compare.go — Compare: two bundles, or one bundle with itself.
//
// The usual question is "same incident, different duration": last week's capture against
// this week's, or the kill this morning against the one last night. Each incident of the
// first bundle is paired with the incident of the second that shares most of its record
// kinds, and the pair is read record by record: what both have and how far into the incident
// it came, what only one has, and how long each lasted. Comparing a bundle with itself pairs
// each incident with the most similar OTHER one, which is the "two incidents of the same
// kind" case.

import (
	"math"
	"net/http"
	"sort"
)

type lsCmpRow struct {
	Label string   `json:"label"`
	Kind  string   `json:"kind"` // recorded | absent
	Node  string   `json:"node,omitempty"`
	AAt   *float64 `json:"aAt,omitempty"` // seconds into the incident
	BAt   *float64 `json:"bAt,omitempty"`
	AEv   int      `json:"aEv,omitempty"`
	BEv   int      `json:"bEv,omitempty"`
	ASrc  int      `json:"aSrc"`
	BSrc  int      `json:"bSrc"`
	ALine int      `json:"aLine,omitempty"`
	BLine int      `json:"bLine,omitempty"`
}

type lsCmpPair struct {
	A      lsIncident  `json:"a"`
	B      *lsIncident `json:"b,omitempty"`
	Score  float64     `json:"score"`
	ADur   float64     `json:"aDur"`
	BDur   float64     `json:"bDur,omitempty"`
	Rows   []lsCmpRow  `json:"rows,omitempty"`
	OnlyA  int         `json:"onlyA"`
	OnlyB  int         `json:"onlyB"`
	Both   int         `json:"both"`
	Saying string      `json:"saying"`
}

type lsCompare struct {
	A     string       `json:"a"`
	B     string       `json:"b"`
	Same  bool         `json:"same"`
	Pairs []lsCmpPair  `json:"pairs"`
	OnlyB []lsIncident `json:"onlyB,omitempty"` // incidents of B that nothing in A resembles
}

// lsCompareMin is the least share of record kinds two incidents must have in common to be
// called the same kind of incident.
const lsCompareMin = 0.35

func lsJaccard(a, b []string) float64 {
	have := map[string]bool{}
	union := map[string]bool{}
	for _, l := range a {
		have[l], union[l] = true, true
	}
	shared := 0
	for _, l := range b {
		union[l] = true
		if have[l] {
			shared++
		}
	}
	if len(union) == 0 {
		return 0
	}
	return float64(shared) / float64(len(union))
}

func lsCompareBundles(a, b *lsBundle, same bool) lsCompare {
	out := lsCompare{Same: same, Pairs: []lsCmpPair{}}
	ia, ib := lsBuildIncidents(a), lsBuildIncidents(b)
	usedB := map[string]bool{}
	sameNames := map[string]bool{}
	for _, s := range a.Sources {
		for _, t := range b.Sources {
			if lsNode(a, s.Idx) == lsNode(b, t.Idx) {
				sameNames[lsNode(a, s.Idx)] = true
			}
		}
	}
	for _, x := range ia {
		p := lsCmpPair{A: x, ADur: x.To - x.From}
		sig := lsIncSignature(x)
		best, bestScore := -1, 0.0
		for j, y := range ib {
			if same && y.ID == x.ID {
				continue
			}
			if sc := lsJaccard(sig, lsIncSignature(y)); sc > bestScore {
				best, bestScore = j, sc
			}
		}
		if best >= 0 && bestScore >= lsCompareMin {
			y := ib[best]
			usedB[y.ID] = true
			p.B, p.Score, p.BDur = &y, math.Round(bestScore*100)/100, y.To-y.From
			p.Rows, p.Both, p.OnlyA, p.OnlyB = lsCompareSteps(a, x, b, y, sameNames)
		}
		p.Saying = lsCompareSaying(p, same)
		out.Pairs = append(out.Pairs, p)
	}
	if !same {
		for _, y := range ib {
			if !usedB[y.ID] {
				out.OnlyB = append(out.OnlyB, y)
			}
		}
	}
	return out
}

// lsCompareSteps pairs the two incidents' records by kind (and by node, when the bundles name
// the same nodes), in order, each with the nearest by its offset into its incident.
func lsCompareSteps(a *lsBundle, x lsIncident, b *lsBundle, y lsIncident, sameNames map[string]bool) (rows []lsCmpRow, both, onlyA, onlyB int) {
	used := map[int]bool{}
	for _, s := range x.Steps {
		node := lsNode(a, s.Src)
		at := math.Round((s.TS-x.From)*10) / 10
		row := lsCmpRow{Label: s.Label, Kind: s.Kind, Node: node, AAt: &at, AEv: s.Ev, ASrc: s.Src, ALine: s.Line, BSrc: -1}
		bi, bd := -1, math.MaxFloat64
		for i, t := range y.Steps {
			if used[i] || t.Label != s.Label || (sameNames[node] && lsNode(b, t.Src) != node) {
				continue
			}
			if d := math.Abs((t.TS - y.From) - at); d < bd {
				bi, bd = i, d
			}
		}
		if bi >= 0 {
			t := y.Steps[bi]
			used[bi] = true
			bt := math.Round((t.TS-y.From)*10) / 10
			row.BAt, row.BEv, row.BSrc, row.BLine = &bt, t.Ev, t.Src, t.Line
			both++
		} else {
			onlyA++
		}
		rows = append(rows, row)
	}
	for i, t := range y.Steps {
		if used[i] {
			continue
		}
		bt := math.Round((t.TS-y.From)*10) / 10
		rows = append(rows, lsCmpRow{Label: t.Label, Kind: t.Kind, Node: lsNode(b, t.Src), BAt: &bt, BEv: t.Ev, BSrc: t.Src, BLine: t.Line, ASrc: -1})
		onlyB++
	}
	sort.SliceStable(rows, func(i, j int) bool { return lsCmpAt(rows[i]) < lsCmpAt(rows[j]) })
	return rows, both, onlyA, onlyB
}

func lsCmpAt(r lsCmpRow) float64 {
	if r.AAt != nil {
		return *r.AAt
	}
	return *r.BAt
}

func lsCompareSaying(p lsCmpPair, same bool) string {
	if p.B == nil {
		if same {
			return "Nothing else in this bundle is the same kind of incident."
		}
		return "Nothing in the other bundle is the same kind of incident."
	}
	s := "The same kind of incident"
	if p.Score < 0.7 {
		s = "A similar incident"
	}
	d := p.BDur - p.ADur
	switch {
	case p.ADur < 1 && p.BDur < 1:
		s += ", each at a single moment"
	case math.Abs(d) < 2 || math.Abs(d) < 0.1*math.Max(p.ADur, p.BDur):
		s += ", about as long (" + lsDur(p.ADur) + " and " + lsDur(p.BDur) + ")"
	case d > 0:
		s += ", " + lsDur(d) + " longer in the second (" + lsDur(p.ADur) + " → " + lsDur(p.BDur) + ")"
	default:
		s += ", " + lsDur(-d) + " shorter in the second (" + lsDur(p.ADur) + " → " + lsDur(p.BDur) + ")"
	}
	s += "."
	if p.OnlyA+p.OnlyB > 0 {
		s += " " + itoa(p.Both) + " record(s) in both"
		if p.OnlyA > 0 {
			s += ", " + itoa(p.OnlyA) + " only in the first"
		}
		if p.OnlyB > 0 {
			s += ", " + itoa(p.OnlyB) + " only in the second"
		}
		s += "."
	} else {
		s += " Every record is in both."
	}
	return s
}

// handleLogCompare compares two bundles (?a=&b=), or a bundle with itself (b omitted).
func (a *App) handleLogCompare(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	q := r.URL.Query()
	ra := lsGet(q.Get("a"))
	bid := q.Get("b")
	if bid == "" {
		bid = q.Get("a")
	}
	rb := lsGet(bid)
	if ra == nil || rb == nil {
		writeErr(w, http.StatusNotFound, "log bundle not found (bundles are kept in memory and do not survive an app restart)")
		return
	}
	ba, bb := ra.parsed(), rb.parsed()
	if ba == nil || bb == nil {
		writeErr(w, http.StatusNotFound, "no such bundle")
		return
	}
	c := lsCompareBundles(ba, bb, ra == rb)
	c.A, c.B = ra.ID, rb.ID
	writeJSON(w, http.StatusOK, c)
}
