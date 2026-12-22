package main

// pktview.go — the reading endpoints over a ready capture (spec 10.1): exchanges,
// chains, one chain in full, findings, the Overview's lanes and the Ladder's rows.
//
// The model (pktexchange.go, pktchain.go) is built on first use and kept per capture,
// next to the decode it was built from: a capture is decoded once and read many times,
// and a chain's detail is cheap once its exchanges exist. A capture that is decoded
// again (a new decode replaces the pointer) gets a new model. The browser is sent the
// window it draws, never the whole model.

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type pktViewEntry struct {
	once     sync.Once
	decoded  *pktDecoded
	model    *pktModel
	fonce    sync.Once
	findings []pktFinding
}

var pktViews = struct {
	sync.Mutex
	m map[string]*pktViewEntry
}{m: map[string]*pktViewEntry{}}

// pktModelInput is what a capture knows about its hosts and taps.
func pktModelInput(c *pktCapture, d *pktDecoded) pktModelIn {
	pub := c.public()
	in := pktModelIn{D: d, Names: map[string]string{}, TapOf: map[string]string{}, Taps: len(pub.Taps)}
	for _, h := range pub.Hosts {
		if h.Name != "" {
			in.Names[h.IP] = h.Name
		}
	}
	for _, t := range pub.Taps {
		for _, ip := range t.Addresses {
			in.TapOf[ip] = t.ID
			if in.Names[ip] == "" && t.Label != "" {
				in.Names[ip] = t.Label
			}
		}
	}
	return in
}

// pktView returns the capture's model, building it on first use.
func (a *App) pktView(w http.ResponseWriter, r *http.Request) (*pktCapture, *pktViewEntry, bool) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return nil, nil, false
	}
	d := c.snapshot()
	if d == nil {
		writeErr(w, http.StatusConflict, "capture is not decoded yet")
		return nil, nil, false
	}
	return c, pktViewOf(c, d), true
}

// pktViewOf is a decoded capture's model, built once.
func pktViewOf(c *pktCapture, d *pktDecoded) *pktViewEntry {
	pktViews.Lock()
	e := pktViews.m[c.ID]
	if e == nil || e.decoded != d {
		e = &pktViewEntry{decoded: d}
		pktViews.m[c.ID] = e
	}
	// Forget the models of captures the registry has let go of.
	for id := range pktViews.m {
		if pktGet(id) == nil {
			delete(pktViews.m, id)
		}
	}
	pktViews.Unlock()
	e.once.Do(func() { e.model = pktBuildModel(pktModelInput(c, d)) })
	return e
}

// allFindings is every chain's findings, computed once per model with no delays.
func (e *pktViewEntry) allFindings() []pktFinding {
	e.fonce.Do(func() {
		m := e.model
		for _, ch := range m.Chains {
			if ch.Folded {
				continue
			}
			t := m.chainTime(ch, nil)
			e.findings = append(e.findings, m.chainFindings(ch, t, m.chainRoundTrips(ch))...)
		}
		sort.SliceStable(e.findings, func(i, j int) bool {
			ri, rj := pktSeverityRank(e.findings[i].Severity), pktSeverityRank(e.findings[j].Severity)
			if ri != rj {
				return ri < rj
			}
			return e.findings[i].At < e.findings[j].At
		})
	})
	return e.findings
}

// pktViewQuery is the window, filter and paging of a reading request.
type pktViewQuery struct {
	From, To      float64
	Filter        *pktFilter
	Limit, Offset int
	Folded        bool
}

func pktParseViewQuery(w http.ResponseWriter, r *http.Request, m *pktModel, defLimit int) (pktViewQuery, bool) {
	q := r.URL.Query()
	num := func(keys ...string) float64 {
		for _, k := range keys {
			if v, err := strconv.ParseFloat(q.Get(k), 64); err == nil {
				return v
			}
		}
		return 0
	}
	f, err := pktParseFilter(q.Get("filter"), m.in.Names)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return pktViewQuery{}, false
	}
	return pktViewQuery{
		From: num("from", "fromTs"), To: num("to", "toTs"), Filter: f,
		Limit:  pktClamp(atoiDef(q.Get("limit"), 0), 1, 5000, defLimit),
		Offset: atoiDef(q.Get("offset"), 0),
		Folded: q.Get("folded") == "1" || q.Get("folded") == "true",
	}, true
}

// overlaps reports whether [s,e] meets the query's window.
func (q pktViewQuery) overlaps(s, e float64) bool {
	if q.From > 0 && e < q.From {
		return false
	}
	if q.To > 0 && s > q.To {
		return false
	}
	return true
}

// handlePktExchanges returns a page of exchanges in a window, filtered.
func (a *App) handlePktExchanges(w http.ResponseWriter, r *http.Request) {
	_, e, ok := a.pktView(w, r)
	if !ok {
		return
	}
	m := e.model
	q, ok := pktParseViewQuery(w, r, m, 500)
	if !ok {
		return
	}
	list := append([]*pktExchange(nil), m.Exchanges...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Start < list[j].Start })
	out := []*pktExchange{}
	matched := 0
	for _, x := range list {
		if (x.Folded && !q.Folded) || x.absorbed || !q.overlaps(x.Start, x.End) || !q.Filter.MatchExchange(m, x) {
			continue
		}
		matched++
		if matched > q.Offset && len(out) < q.Limit {
			out = append(out, x)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"exchanges": out, "matched": matched, "total": len(m.Exchanges), "offset": q.Offset, "limit": q.Limit,
	})
}

// chainMatches reports whether any exchange of a chain passes the filter.
func (m *pktModel) chainMatches(c *pktChain, f *pktFilter) bool {
	if f.Empty() {
		return true
	}
	for _, id := range c.members {
		if f.MatchExchange(m, m.Exchanges[id]) {
			return true
		}
	}
	return false
}

// handlePktChains lists the chains in a window, with their summaries.
func (a *App) handlePktChains(w http.ResponseWriter, r *http.Request) {
	_, e, ok := a.pktView(w, r)
	if !ok {
		return
	}
	m := e.model
	q, ok := pktParseViewQuery(w, r, m, 500)
	if !ok {
		return
	}
	perChain := map[int]int{}
	for _, f := range e.allFindings() {
		perChain[f.Chain]++
	}
	type row struct {
		*pktChain
		Findings int `json:"findings"`
	}
	out := []row{}
	matched, folded := 0, 0
	for _, c := range m.Chains {
		if c.Folded && !q.Folded {
			folded++
			continue
		}
		if !q.overlaps(c.Start, c.End) || !m.chainMatches(c, q.Filter) {
			continue
		}
		matched++
		if matched > q.Offset && len(out) < q.Limit {
			out = append(out, row{c, perChain[c.ID]})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"chains": out, "matched": matched, "total": len(m.Chains), "folded": folded, "offset": q.Offset, "limit": q.Limit,
	})
}

// pktParseDelays reads "intranet-01:200,ps-01:5" (milliseconds per host).
func pktParseDelays(s string) map[string]float64 {
	out := map[string]float64{}
	for _, part := range strings.Split(s, ",") {
		i := strings.LastIndex(part, ":")
		if i <= 0 {
			continue
		}
		if v, err := strconv.ParseFloat(strings.TrimSpace(part[i+1:]), 64); err == nil && v > 0 {
			out[strings.TrimSpace(part[:i])] = v
		}
	}
	return out
}

// handlePktChain returns one chain: its tree, where its time went, its round trips and
// its findings. `delay=intranet-01:200` names a network delay DBCanvas set, so the time
// attribution can say what it includes.
func (a *App) handlePktChain(w http.ResponseWriter, r *http.Request) {
	_, e, ok := a.pktView(w, r)
	if !ok {
		return
	}
	cid, err := strconv.Atoi(r.PathValue("cid"))
	d := e.model.chainDetail(cid, pktParseDelays(r.URL.Query().Get("delay")))
	if err != nil || d == nil {
		writeErr(w, http.StatusNotFound, "chain not found")
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// pktIssueRow is one per-frame issue, attached to its message.
type pktIssueRow struct {
	Message  int     `json:"message"`
	Exchange int     `json:"exchange"`
	Chain    int     `json:"chain"`
	Frames   []int   `json:"frames"`
	At       float64 `json:"at"`
	Text     string  `json:"text"`
}

// handlePktFindings returns every chain's findings, and today's per-frame issues
// attached to the message they belong to.
func (a *App) handlePktFindings(w http.ResponseWriter, r *http.Request) {
	_, e, ok := a.pktView(w, r)
	if !ok {
		return
	}
	m := e.model
	issues := []pktIssueRow{}
	count := 0
	for i := range m.Messages {
		msg := &m.Messages[i]
		for _, is := range msg.Issues {
			count++
			if len(issues) >= 1000 {
				continue
			}
			ch := -1
			if msg.Exchange >= 0 {
				ch = m.Exchanges[msg.Exchange].Chain
			}
			issues = append(issues, pktIssueRow{Message: msg.ID, Exchange: msg.Exchange, Chain: ch, Frames: msg.Frames, At: msg.Sent, Text: is})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": e.allFindings(), "issues": issues, "issueCount": count})
}

// pktLane is one pair of hosts on the Overview.
type pktLane struct {
	A         string         `json:"a"`
	B         string         `json:"b"`
	AName     string         `json:"aName"`
	BName     string         `json:"bName"`
	Exchanges int            `json:"exchanges"`
	Errors    int            `json:"errors"`
	Counts    []int          `json:"counts"`
	ErrorsAt  []int          `json:"errorsAt"`
	Protos    map[string]int `json:"protos"`
}

// handlePktOverview returns one lane per pair of hosts that talked, with exchanges and
// errors bucketed over the window.
func (a *App) handlePktOverview(w http.ResponseWriter, r *http.Request) {
	_, e, ok := a.pktView(w, r)
	if !ok {
		return
	}
	m := e.model
	q, ok := pktParseViewQuery(w, r, m, 500)
	if !ok {
		return
	}
	n := pktClamp(atoiDef(r.URL.Query().Get("buckets"), 0), 2, 2000, 200)
	from, to := q.From, q.To
	if from == 0 || to == 0 {
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, x := range m.Exchanges {
			if x.Start > 0 {
				lo, hi = math.Min(lo, x.Start), math.Max(hi, x.End)
			}
		}
		if from == 0 {
			from = lo
		}
		if to == 0 {
			to = hi
		}
	}
	if math.IsInf(from, 0) || to <= from {
		writeJSON(w, http.StatusOK, map[string]any{"fromTs": from, "toTs": to, "lanes": []pktLane{}})
		return
	}
	width := (to - from) / float64(n)
	lanes := map[string]*pktLane{}
	var order []string
	for _, x := range m.Exchanges {
		if x.Kind == "connection" || x.absorbed || x.Client == "" || (x.Folded && !q.Folded) {
			continue
		}
		if x.Start < from || x.Start > to || !q.Filter.MatchExchange(m, x) {
			continue
		}
		ha, hb := m.host(x.Client), m.host(x.Server)
		if hb < ha {
			ha, hb = hb, ha
		}
		k := ha + "|" + hb
		l := lanes[k]
		if l == nil {
			l = &pktLane{A: ha, B: hb, AName: m.nameIP(ha), BName: m.nameIP(hb), Counts: make([]int, n), ErrorsAt: make([]int, n), Protos: map[string]int{}}
			lanes[k] = l
			order = append(order, k)
		}
		b := int((x.Start - from) / width)
		if b >= n {
			b = n - 1
		}
		l.Exchanges++
		l.Counts[b]++
		l.Protos[x.Proto]++
		if x.Outcome == "error" {
			l.Errors++
			l.ErrorsAt[b]++
		}
	}
	out := make([]pktLane, 0, len(order))
	for _, k := range order {
		out = append(out, *lanes[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Exchanges > out[j].Exchanges })
	writeJSON(w, http.StatusOK, map[string]any{"fromTs": from, "toTs": to, "bucketMs": width * 1000, "buckets": n, "lanes": out})
}

// pktLadderRow is one row of the Ladder, ready to draw.
type pktLadderRow struct {
	Kind     string  `json:"kind"` // chain | exchange | message | frame
	T        float64 `json:"t"`    // epoch seconds: sent
	End      float64 `json:"end"`  // epoch seconds: answered / arrived
	From     string  `json:"from"`
	To       string  `json:"to"`
	FromIP   string  `json:"fromIp"`
	ToIP     string  `json:"toIp"`
	Label    string  `json:"label"`
	Proto    string  `json:"proto"`
	Outcome  string  `json:"outcome,omitempty"`
	Result   string  `json:"result,omitempty"`
	DurMS    float64 `json:"durMs"`
	Chain    int     `json:"chain"`
	Exchange int     `json:"exchange"`
	Message  int     `json:"message"`
	Frame    int     `json:"frame,omitempty"`
	Depth    int     `json:"depth"`
	Open     bool    `json:"open,omitempty"`
	Secret   bool    `json:"secret,omitempty"`
	Weak     bool    `json:"weak,omitempty"`
	Folded   int     `json:"folded,omitempty"` // exchanges folded into this row
	Frames   []int   `json:"frames,omitempty"`
}

// pktLifeline is one host's column in the Ladder.
type pktLifeline struct {
	IP     string `json:"ip"`
	Name   string `json:"name"`
	Tap    string `json:"tap,omitempty"`
	Tapped bool   `json:"tapped"`
}

const pktLadderMax = 5000

// handlePktLadder returns the Ladder's rows for a window at one level: chains (with the
// chains in `open` expanded to their exchanges), exchanges, messages or frames.
func (a *App) handlePktLadder(w http.ResponseWriter, r *http.Request) {
	_, e, ok := a.pktView(w, r)
	if !ok {
		return
	}
	m := e.model
	q, ok := pktParseViewQuery(w, r, m, pktLadderMax)
	if !ok {
		return
	}
	level := r.URL.Query().Get("level")
	if level == "" {
		level = "chain"
	}
	open := map[int]bool{}
	for _, s := range strings.Split(r.URL.Query().Get("open"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			open[n] = true
		}
	}
	rows, total := m.ladderRows(level, q, open)
	truncated := false
	if len(rows) > q.Limit {
		rows, truncated = rows[:q.Limit], true
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"level": level, "lifelines": m.lifelines(rows), "rows": rows, "total": total, "truncated": truncated,
	})
}

func (m *pktModel) exchangeRow(x *pktExchange) pktLadderRow {
	r := pktLadderRow{Kind: "exchange", T: x.Start, End: x.End, From: m.name(x.Client), To: m.name(x.Server),
		FromIP: m.host(x.Client), ToIP: m.host(x.Server), Label: x.Label, Proto: x.Proto, Outcome: x.Outcome,
		Result: x.Result, DurMS: x.DurMS, Chain: x.Chain, Exchange: x.ID, Message: -1, Depth: x.Depth,
		Secret: pktHasClearSecret(x.Secrets), Weak: x.Link != nil && x.Link.Strength == "weak", Frames: x.Frames}
	return r
}

// ladderRows builds the rows of one level in time order.
func (m *pktModel) ladderRows(level string, q pktViewQuery, open map[int]bool) ([]pktLadderRow, int) {
	var rows []pktLadderRow
	switch level {
	case "message":
		for i := range m.Messages {
			msg := &m.Messages[i]
			var x *pktExchange
			if msg.Exchange >= 0 {
				x = m.Exchanges[msg.Exchange]
			}
			if x == nil || (x.Folded && !q.Folded) || !q.overlaps(msg.Sent, msg.Arrived) || !q.Filter.MatchExchange(m, x) {
				continue
			}
			rows = append(rows, pktLadderRow{Kind: "message", T: msg.Sent, End: msg.Arrived, From: m.name(msg.From), To: m.name(msg.To),
				FromIP: m.host(msg.From), ToIP: m.host(msg.To), Label: msg.Label, Proto: msg.Proto, Outcome: x.Outcome,
				DurMS: (msg.Arrived - msg.Sent) * 1000, Chain: x.Chain, Exchange: x.ID, Message: msg.ID, Depth: x.Depth,
				Secret: pktHasClearSecret(msg.Secrets), Frames: msg.Frames})
		}
	case "frame":
		d := m.in.D
		for i := range d.Packets {
			p := &d.Packets[i]
			var x *pktExchange
			if p.No < len(m.frameEx) && m.frameEx[p.No] >= 0 {
				x = m.Exchanges[m.frameEx[p.No]]
			}
			sent, arr := m.sentAt(p), m.arrivedAt(p)
			if (x != nil && x.Folded && !q.Folded) || !q.overlaps(sent, arr) || !q.Filter.MatchFrame(m, p, x) {
				continue
			}
			row := pktLadderRow{Kind: "frame", T: sent, End: arr, From: m.name(p.Src), To: m.name(p.Dst), FromIP: pktHostOf(p.Src),
				ToIP: pktHostOf(p.Dst), Label: p.Info, Proto: p.Proto, DurMS: (arr - sent) * 1000, Chain: -1, Exchange: -1,
				Message: m.frameMsg[p.No], Frame: p.No, Secret: pktHasClearSecret(p.Secrets), Frames: []int{p.No}}
			if x != nil {
				row.Chain, row.Exchange, row.Depth, row.Outcome = x.Chain, x.ID, x.Depth, x.Outcome
			}
			rows = append(rows, row)
		}
	case "exchange":
		for _, c := range m.Chains {
			if (c.Folded && !q.Folded) || !q.overlaps(c.Start, c.End) {
				continue
			}
			rows = append(rows, m.chainExchangeRows(c, q)...)
		}
	default: // chain
		for _, c := range m.Chains {
			if (c.Folded && !q.Folded) || !q.overlaps(c.Start, c.End) || !m.chainMatches(c, q.Filter) {
				continue
			}
			root := m.Exchanges[c.Root]
			r := m.exchangeRow(root)
			r.Kind, r.T, r.End, r.DurMS, r.Label = "chain", c.Start, c.End, c.DurMS, c.Label
			r.Outcome, r.Result, r.Open = c.Outcome, c.Result, open[c.ID]
			r.Secret = c.ClearSecrets > 0
			r.Weak = c.WeakLinks > 0
			r.Frames = nil
			rows = append(rows, r)
			if open[c.ID] {
				sub := m.chainExchangeRows(c, q)
				if len(sub) > 0 && sub[0].Exchange == c.Root {
					sub = sub[1:]
				}
				rows = append(rows, sub...)
			}
		}
	}
	if level == "message" || level == "frame" {
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].T < rows[j].T })
	}
	return rows, len(rows)
}

// chainExchangeRows is a chain's exchanges depth first, folded runs collapsed into one
// row per connection.
func (m *pktModel) chainExchangeRows(c *pktChain, q pktViewQuery) []pktLadderRow {
	var rows []pktLadderRow
	fold := -1
	for _, id := range c.members {
		x := m.Exchanges[id]
		if !q.overlaps(x.Start, x.End) || !q.Filter.MatchExchange(m, x) {
			continue
		}
		if x.Folded && !q.Folded {
			if fold >= 0 && m.Exchanges[rows[fold].Exchange].Stream == x.Stream {
				rows[fold].Folded++
				rows[fold].End = math.Max(rows[fold].End, x.End)
				continue
			}
			r := m.exchangeRow(x)
			r.Folded = 1
			r.Frames = nil
			rows = append(rows, r)
			fold = len(rows) - 1
			continue
		}
		fold = -1
		rows = append(rows, m.exchangeRow(x))
	}
	for i := range rows {
		if rows[i].Folded > 1 {
			rows[i].Label = strconv.Itoa(rows[i].Folded) + " × " + rows[i].Label
		}
	}
	return rows
}

// lifelines orders the hosts of the rows along the path: whoever asks at the top first,
// then what it talks to, then what that talks to.
func (m *pktModel) lifelines(rows []pktLadderRow) []pktLifeline {
	rank := map[string]int{}
	first := map[string]int{}
	n := 0
	see := func(ip string, r int) {
		if ip == "" {
			return
		}
		if old, ok := rank[ip]; !ok || r < old {
			rank[ip] = r
		}
		if _, ok := first[ip]; !ok {
			first[ip] = n
			n++
		}
	}
	for _, r := range rows {
		see(r.FromIP, r.Depth*2)
		see(r.ToIP, r.Depth*2+1)
	}
	// A closed chain is one row, but its lifelines are every host it touched: the
	// directory a login asked is on the Ladder before the login is opened.
	for _, r := range rows {
		if r.Kind != "chain" || r.Chain < 0 || r.Chain >= len(m.Chains) {
			continue
		}
		for _, id := range m.Chains[r.Chain].members {
			x := m.Exchanges[id]
			see(m.host(x.Client), (r.Depth+x.Depth)*2)
			see(m.host(x.Server), (r.Depth+x.Depth)*2+1)
		}
	}
	ips := make([]string, 0, len(rank))
	for ip := range rank {
		ips = append(ips, ip)
	}
	sort.Slice(ips, func(i, j int) bool {
		if rank[ips[i]] != rank[ips[j]] {
			return rank[ips[i]] < rank[ips[j]]
		}
		return first[ips[i]] < first[ips[j]]
	})
	out := make([]pktLifeline, 0, len(ips))
	for _, ip := range ips {
		out = append(out, pktLifeline{IP: ip, Name: m.nameIP(ip), Tap: m.in.TapOf[ip], Tapped: m.tapped(ip)})
	}
	return out
}

// pktHasClearSecret says whether secrets hold a password or an Authorization header, the
// kinds that give the secret away. A scramble or a hash is marked and masked too, but it
// is not the password: the Ladder's "password crossed in the clear" is not shown for it.
func pktHasClearSecret(ss []pktSecret) bool {
	for _, s := range ss {
		if s.Kind == "password" || s.Kind == "authorization" {
			return true
		}
	}
	return false
}
