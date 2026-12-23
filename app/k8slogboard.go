package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// k8slogboard.go: what stands between the log lines (events, the board's own changes) and how
// far the clocks behind them disagree.

func k8sParseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func k8sToneLevel(tone string) string {
	switch tone {
	case toneBad:
		return k8sLevelError
	case toneWarn:
		return k8sLevelWarn
	}
	return k8sLevelInfo
}

func k8sObjName(kind, name string) string { return strings.TrimSpace(kind + " " + name) }

// k8sChangeText is one entry of the journal as a line.
func k8sChangeText(e k8sEntry) string {
	obj := k8sObjName(e.Kind, e.Name)
	switch e.Op {
	case jAdd:
		return obj + ": appeared"
	case jDel:
		return obj + ": gone"
	case jGap:
		return "Not watched until " + time.UnixMilli(e.Until).UTC().Format("15:04:05 UTC") + ". What changed in between is not known."
	case jMod:
		var parts []string
		for i, c := range e.Changes {
			if i == 4 {
				parts = append(parts, fmt.Sprintf("%d more", len(e.Changes)-i))
				break
			}
			switch {
			case c.From == "":
				parts = append(parts, c.Key+" "+c.To)
			case c.To == "":
				parts = append(parts, c.Key+" "+c.From+" → none")
			default:
				parts = append(parts, c.Key+" "+c.From+" → "+c.To)
			}
		}
		if len(parts) == 0 {
			parts = []string{"changed"}
		}
		return obj + ": " + strings.Join(parts, ", ")
	}
	if e.Name != "" && e.Text != "" {
		return obj + ": " + e.Text
	}
	return e.Text
}

// k8sEventRow is an event as a row. t is when it (last) happened.
func k8sEventRow(e *k8sEvent, ns int64, count int, seq int64) *k8sLogRow {
	level := k8sLevelInfo
	if e.Type == "Warning" {
		level = k8sLevelWarn
	}
	r := &k8sLogRow{ID: "event/" + e.UID + "/" + strconv.Itoa(count), T: float64(ns) / 1e6, Src: "events", Kind: "event", Level: level,
		Text: k8sMaskLine(e.Reason + ": " + strings.TrimSpace(e.Message)), UID: e.ObjUID, ObjKind: e.Kind, NS: e.Namespace, Name: e.Name,
		Seq: seq, Reason: e.Reason, ns: ns, n: int(seq)}
	if count > 1 {
		r.Count = count
		if t := k8sParseTime(e.First); !t.IsZero() {
			r.First = t.UnixMilli()
		}
	}
	return r
}

// k8sEntryRow is a journal entry as a row, or nil when it is none.
func k8sEntryRow(e k8sEntry) *k8sLogRow {
	if e.Op == jEvent {
		if e.Event == nil {
			return nil
		}
		t := k8sParseTime(e.Event.Last)
		ns := e.T * 1e6
		if !t.IsZero() {
			// Most events know only the second; the watcher saw it within that second.
			if d := e.T - t.UnixMilli(); t.Nanosecond() != 0 || d < 0 || d >= 1000 {
				ns = t.UnixNano()
			}
		}
		return k8sEventRow(e.Event, ns, e.Event.Count, e.Seq)
	}
	if e.Op == jBase {
		return nil
	}
	at := e.T
	if (e.Op == jBookmark || e.Op == jNote) && e.Until > 0 {
		at = e.Until // written later about this moment
	}
	r := &k8sLogRow{ID: "change/" + strconv.FormatInt(e.Seq, 10), T: float64(at), Src: "changes", Kind: "change", Level: k8sToneLevel(e.Tone),
		Text: k8sChangeText(e), UID: e.UID, ObjKind: e.Kind, NS: e.Namespace, Name: e.Name, Seq: e.Seq, Op: e.Op, ns: at * 1e6, n: int(e.Seq)}
	if e.Op == jGap {
		r.Until = e.Until
	}
	return r
}

// k8sLogScope says whether an object's events and changes belong beside the chosen logs.
func k8sLogScope(q *k8sLogQuery, moments ...*k8sMoment) func(uid, kind, ns, name string) bool {
	if q.Scope == "all" {
		return func(string, string, string, string) bool { return true }
	}
	if q.Scope == "ns" {
		spaces := map[string]bool{"": true}
		for _, s := range q.Sources {
			spaces[s.NS] = true
		}
		if len(q.Sources) == 0 {
			return func(string, string, string, string) bool { return true }
		}
		return func(_, kind, ns, _ string) bool { return spaces[ns] }
	}
	uids, refs := map[string]bool{}, map[string]bool{}
	for _, u := range q.UIDs {
		uids[u] = true
	}
	for _, s := range q.Sources {
		refs[k8sRefKey("Pod", s.NS, s.Pod)] = true
	}
	for _, m := range moments {
		if m == nil {
			continue
		}
		pods := map[string]bool{}
		for _, s := range q.Sources {
			if p := m.find("Pod", s.NS, s.Pod); p != nil {
				pods[k8sUID(p)] = true
				uids[k8sUID(p)] = true
			}
		}
		up := map[string][]string{}
		for _, e := range m.graph() {
			switch e.Type {
			case edgeOwns:
				up[e.To] = append(up[e.To], e.From)
			case edgeMounts, edgeRunsOn:
				if pods[e.From] {
					uids[e.To] = true
				}
			case edgeSelects, edgeServes:
				if pods[e.To] {
					uids[e.From] = true
				}
			}
		}
		var climb func(string)
		climb = func(u string) {
			for _, o := range up[u] {
				if !uids[o] {
					uids[o] = true
					climb(o)
				}
			}
		}
		for u := range pods {
			climb(u)
		}
	}
	return func(uid, kind, ns, name string) bool { return uids[uid] || refs[k8sRefKey(kind, ns, name)] }
}

// boardRows is the events and changes of a span, all of them.
func (s *k8sSource) boardRows(q *k8sLogQuery, sp k8sLogSpan, m, then *k8sMoment) []*k8sLogRow {
	in := k8sLogScope(q, then, m)
	var out []*k8sLogRow
	add := func(r *k8sLogRow) {
		if r == nil || (sp.lo > 0 && r.ns <= sp.lo) || (sp.hi > 0 && r.ns >= sp.hi) || !q.keeps(r) || (q.Match != nil && !q.Match(r.Text) && !q.Match(r.Name)) {
			return
		}
		out = append(out, r)
	}
	firstOf := func(e *k8sEvent) {
		// The API server keeps the first and the last time of a repeated event, nothing between.
		if a, b := k8sParseTime(e.First), k8sParseTime(e.Last); e.Count > 1 && !a.IsZero() && b.Sub(a) >= time.Second {
			add(k8sEventRow(e, a.UnixNano(), 1, 0))
		}
	}
	j := s.Journal()
	if j == nil {
		if m != nil && q.Events {
			for i := range m.Events {
				if e := &m.Events[i]; in(e.ObjUID, e.Kind, e.Namespace, e.Name) {
					firstOf(e)
					t := k8sParseTime(e.Last)
					if t.IsZero() {
						continue
					}
					add(k8sEventRow(e, t.UnixNano(), e.Count, 0))
				}
			}
		}
	} else {
		// Everything is looked at: an event found when the recording started, and a note written
		// later, belong to a time before their place in the journal.
		seen := map[string]bool{}
		for _, e := range j.between(0, 0) {
			if e.Op == jEvent {
				if !q.Events || e.Event == nil || !in(e.UID, e.Kind, e.Namespace, e.Name) {
					continue
				}
				if !seen[e.Event.UID] {
					seen[e.Event.UID] = true
					firstOf(e.Event)
				}
				add(k8sEntryRow(e))
				continue
			}
			if !q.Changes || (e.Quiet && !q.Quiet) || (e.Op != jGap && e.UID != "" && !in(e.UID, e.Kind, e.Namespace, e.Name)) {
				continue
			}
			add(k8sEntryRow(e))
		}
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i].ns < out[k].ns })
	return out
}

// ---------------------------------------------------------------- clocks

// k8sNodeClock is how far a node's clock is ahead of the API server's, as far as it can be told.
type k8sNodeClock struct {
	Ms    int64  // 0 with Known: within a second
	Known bool   //
	Basis string // how it is known
}

type k8sClockRow struct {
	Src   string `json:"src,omitempty"`
	Node  string `json:"node,omitempty"`
	Ms    int64  `json:"ms"` // ahead of the API server, or of the time Kubernetes gave the line
	About string `json:"about"`
	Basis string `json:"basis"`
}

type k8sClocks struct {
	Text  string        `json:"text,omitempty"`
	MaxMs int64         `json:"maxMs"`
	Rows  []k8sClockRow `json:"rows"`
}

var k8sClockCache = struct {
	sync.Mutex
	at map[string]time.Time
	m  map[string]map[string]k8sNodeClock
}{at: map[string]time.Time{}, m: map[string]map[string]k8sNodeClock{}}

// k8sNodeClocks compares each node's clock with the API server's. A node renews its lease every
// ten seconds: it writes its own time into it, and the API server notes when it took the write.
func k8sNodeClocks(ctx context.Context, src string, api *k8sAPI) map[string]k8sNodeClock {
	c := &k8sClockCache
	c.Lock()
	if time.Since(c.at[src]) < time.Minute {
		defer c.Unlock()
		return c.m[src]
	}
	c.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	b, err := api.get(ctx, "/apis/coordination.k8s.io/v1/namespaces/kube-node-lease/leases")
	if err != nil {
		return nil
	}
	out := k8sLeaseClocks(b)
	c.Lock()
	defer c.Unlock()
	if len(c.at) > 50 {
		clear(c.at)
		clear(c.m)
	}
	c.at[src], c.m[src] = time.Now(), out
	return out
}

func k8sLeaseClocks(b []byte) map[string]k8sNodeClock {
	var list struct {
		Items []struct {
			Metadata struct {
				Name          string `json:"name"`
				ManagedFields []struct {
					Time time.Time `json:"time"`
				} `json:"managedFields"`
			} `json:"metadata"`
			Spec struct {
				RenewTime time.Time `json:"renewTime"`
			} `json:"spec"`
		} `json:"items"`
	}
	json.Unmarshal(b, &list)
	out := map[string]k8sNodeClock{}
	for _, it := range list.Items {
		var api time.Time
		for _, f := range it.Metadata.ManagedFields {
			if f.Time.After(api) {
				api = f.Time
			}
		}
		if api.IsZero() || it.Spec.RenewTime.IsZero() {
			continue
		}
		// The API server's stamp is cut to the second, so the real one is up to a second later.
		c := k8sNodeClock{Known: true, Basis: "the time in its lease against the API server's"}
		switch d := it.Spec.RenewTime.Sub(api).Milliseconds(); {
		case d > 1000:
			c.Ms = d - 500
		case d < -1000:
			c.Ms = d - 500
		}
		out[it.Metadata.Name] = c
	}
	return out
}

// k8sEventClocks reads the same from the kubelets' events: first seen by the node's clock, stored
// by the API server's. Storing can be late, never early, so the closest pair counts.
func k8sEventClocks(events []k8sEvent) map[string]k8sNodeClock {
	n, best := map[string]int{}, map[string]time.Duration{}
	for _, e := range events {
		first := k8sParseTime(e.First)
		if e.Host == "" || first.IsZero() {
			continue
		}
		d := time.Duration(0)
		if e.Created != "" {
			d = first.Sub(k8sParseTime(e.Created))
		}
		if old, ok := best[e.Host]; !ok || d > old {
			best[e.Host] = d
		}
		n[e.Host]++
	}
	out := map[string]k8sNodeClock{}
	for host, d := range best {
		if n[host] < 3 {
			continue
		}
		c := k8sNodeClock{Known: true, Basis: "its events against when the API server stored them"}
		if d > time.Second || d < -time.Second {
			c.Ms = d.Milliseconds()
		}
		out[host] = c
	}
	return out
}

func k8sAbout(ms int64) string {
	a := ms
	if a < 0 {
		a = -a
	}
	switch {
	case a < 1000:
		return fmt.Sprintf("%d ms", a)
	case a < 90_000:
		return plural(int((a+500)/1000), "1 second", strconv.FormatInt((a+500)/1000, 10)+" seconds")
	case a < 90*60_000:
		return strconv.FormatInt((a+30_000)/60_000, 10) + " minutes"
	}
	h := strconv.FormatFloat(float64((a+15*60_000)/(30*60_000))/2, 'f', -1, 64)
	return h + map[bool]string{true: " hour", false: " hours"}[h == "1"]
}

// k8sClocksOf says how far the clocks behind a page disagree.
func k8sClocksOf(m *k8sMoment, bySrc map[string][]*k8sLogRow, nodes map[string]k8sNodeClock) k8sClocks {
	c := k8sClocks{Rows: []k8sClockRow{}}
	used := map[string]bool{}
	var keys []string
	for k := range bySrc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(nodes) == 0 && m != nil {
		nodes = k8sEventClocks(m.Events)
	}
	for _, k := range keys {
		rows := bySrc[k]
		if m != nil {
			if o := m.object(rows[0].UID); o != nil && o.Node != "" {
				used[o.Node] = true
			}
		}
		if rows[0].own == rows[0].ns && rows[0].own != 0 {
			continue // a capture: the line's own time is the only one
		}
		var d []int64
		whole := true
		for _, r := range rows {
			if r.own != 0 && !r.Approx {
				d = append(d, r.own-r.ns)
				whole = whole && r.own%1e9 == 0
			}
		}
		if len(d) < 3 {
			continue
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		// A line is written after its time was taken, so the least delay is nearest the truth.
		off := d[len(d)*9/10]
		if whole {
			off += 500e6 // the program keeps only the second
			if off > -1e9 && off < 1e9 {
				continue
			}
		}
		if ms := off / 1e6; ms != 0 {
			c.Rows = append(c.Rows, k8sClockRow{Src: k, Ms: ms, About: k8sAbout(ms), Basis: "the time in its lines against the time Kubernetes gave them"})
		}
	}
	known := 0
	var far *k8sClockRow
	var names []string
	for n := range used {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		x, ok := nodes[n]
		if !ok || !x.Known {
			continue
		}
		known++
		about := k8sAbout(x.Ms)
		if x.Ms == 0 {
			about = "under a second"
		}
		c.Rows = append(c.Rows, k8sClockRow{Node: n, Ms: x.Ms, About: about, Basis: x.Basis})
	}
	var srcMax int64
	for i := range c.Rows {
		r := &c.Rows[i]
		ms := max64(r.Ms, -r.Ms)
		c.MaxMs = max64(c.MaxMs, ms)
		if r.Node != "" && ms > 0 && (far == nil || ms > max64(far.Ms, -far.Ms)) {
			far = r
		}
		if r.Src != "" {
			srcMax = max64(srcMax, ms)
		}
	}
	way := func(ms int64) string {
		if ms < 0 {
			return "behind"
		}
		return "ahead of"
	}
	switch {
	case far != nil:
		c.Text = fmt.Sprintf("The clock of %s is about %s %s the API server's, so its lines and the events around them may be out of order by that much.", far.Node, far.About, way(far.Ms))
	case srcMax >= 25*60_000:
		c.Text = "Some containers write their times " + k8sAbout(srcMax) + " away from the cluster's, most likely another time zone. The order here is by the cluster's time."
	case srcMax >= 5:
		c.Text = "Container clocks differ by up to " + k8sAbout(srcMax) + " here, so lines that close together may be out of order."
	case known > 0:
		c.Text = "The nodes' clocks agree with the API server's to within a second."
	}
	return c
}
