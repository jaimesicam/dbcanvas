package main

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k8sevents.go: every event of a cluster, grouped by reason and object, with what only says that
// a new cluster was starting kept apart.

// k8sCreation is a time in which something new came up.
type k8sCreation struct {
	UID   string `json:"uid"`
	Name  string `json:"name"`
	NS    string `json:"ns"`
	From  int64  `json:"from"`
	Until int64  `json:"until"`
}

// k8sStartupEvents finds the probe failures of a start: those of a new cluster's pods within
// Operator Summary's creation window (opCreationWindow), and those of any other pod within the
// Kubernetes cluster's own. A pod that never became ready is not excused once the window is
// over, nor at any time when it belongs to no database cluster.
func k8sStartupEvents(m *k8sMoment, events []k8sEvent) (map[string]bool, []k8sCreation) {
	out := map[string]bool{}
	var windows []k8sCreation
	used := map[string]bool{}
	if m == nil {
		return out, nil
	}
	any := false
	for i := range events {
		any = any || k8sIsProbeEvent(&events[i])
	}
	if !any {
		return out, nil
	}
	var k *k8sKin
	var born time.Time
	for _, n := range m.ofKind("Node") {
		if t := k8sParseTime(n.Metadata.CreationTimestamp); !t.IsZero() && (born.IsZero() || t.Before(born)) {
			born = t
		}
	}
	for i := range events {
		e := &events[i]
		if !k8sIsProbeEvent(e) {
			continue
		}
		pod := m.item(e.ObjUID)
		if pod == nil {
			pod = m.find("Pod", e.Namespace, e.Name)
		}
		if pod == nil && isSystemNamespace(e.Namespace) {
			// Kubernetes' own pods are replaced while it sets itself up.
			if last := k8sParseTime(e.Last); !born.IsZero() && !last.Before(born) && !last.After(born.Add(opCreationWindow)) {
				out[e.UID] = true
			}
			continue
		}
		if pod == nil || (e.ObjUID != "" && pod.Metadata.UID != "" && pod.Metadata.UID != e.ObjUID) {
			continue
		}
		if k == nil {
			k = k8sKinOf(m)
		}
		last := k8sParseTime(e.Last)
		if last.IsZero() {
			continue
		}
		win := k8sCreation{Name: "the Kubernetes cluster"}
		from := born
		root := k.root(k8sUID(pod))
		if root != "" {
			cr := m.item(root)
			from = k8sParseTime(cr.Metadata.CreationTimestamp)
			win = k8sCreation{UID: root, Name: cr.Metadata.Name, NS: cr.Metadata.Namespace}
		}
		if from.IsZero() {
			continue
		}
		until := from.Add(opCreationWindow)
		if last.After(until) || last.Before(from) || !(k8sStartedWell(pod) || (root != "" && !m.At.After(until))) {
			continue
		}
		out[e.UID] = true
		if key := win.NS + "/" + win.Name; !used[key] {
			used[key] = true
			win.From, win.Until = from.UnixMilli(), until.UnixMilli()
			windows = append(windows, win)
		}
	}
	return out, windows
}

func k8sIsProbeEvent(e *k8sEvent) bool {
	return e.Type == "Warning" && e.Reason == "Unhealthy" && e.Kind == "Pod" && strings.Contains(e.Message, "probe failed")
}

func k8sStartedWell(pod *k3dRawItem) bool {
	o := k3dStateOf(*pod)
	return o.Tone == toneOK || o.Tone == toneDone || strings.HasSuffix(o.Summary, "Completed") || k8sAllContainersReady(pod)
}

func k8sAllContainersReady(pod *k3dRawItem) bool {
	n := 0
	for _, c := range k8sPodContainers(pod) {
		if c.Init {
			continue
		}
		n++
		if !k8sContainerRun(pod, c.Name).Ready {
			return false
		}
	}
	return n > 0
}

type k8sEventText struct {
	Text  string `json:"text"`
	Count int    `json:"count"`
	Last  int64  `json:"last"`
}

type k8sEventGroup struct {
	Key      string         `json:"key"`
	Type     string         `json:"type"`
	Reason   string         `json:"reason"`
	UID      string         `json:"uid,omitempty"`
	Kind     string         `json:"kind"`
	NS       string         `json:"ns"`
	Name     string         `json:"name"`
	Source   string         `json:"source"`
	Count    int            `json:"count"`
	First    int64          `json:"first"`
	Last     int64          `json:"last"`
	Message  string         `json:"message"`
	Messages []k8sEventText `json:"messages,omitempty"`
	Buckets  []int          `json:"buckets"`
	Spread   bool           `json:"spread,omitempty"`
	Startup  bool           `json:"startup,omitempty"`

	texts map[string]*k8sEventText
}

type k8sEventsAnswer struct {
	At            int64            `json:"at"`
	From          int64            `json:"from"`
	To            int64            `json:"to"`
	BucketMs      int64            `json:"bucketMs"`
	Groups        []*k8sEventGroup `json:"groups"`
	Max           int              `json:"max"`
	Warnings      int              `json:"warnings"`
	Normals       int              `json:"normals"`
	Startup       int              `json:"startup"`
	WarningGroups int              `json:"warningGroups"`
	NormalGroups  int              `json:"normalGroups"`
	StartupGroups int              `json:"startupGroups"`
	StartupNote   string           `json:"startupNote,omitempty"`
	Creation      []k8sCreation    `json:"creation,omitempty"`
	Note          string           `json:"note,omitempty"`
}

type k8sEventAsk struct {
	NS       map[string]bool // nil: all
	UID      string
	From, To int64 // ms
	Type     string
	Match    func(string) bool
	Buckets  int
}

// k8sGroupEvents groups a moment's events. seen is the recording's entries up to the moment, or
// nil: with them each repeat has its own time, without them only the first and last are known.
func k8sGroupEvents(m *k8sMoment, seen []k8sEntry, ask k8sEventAsk) *k8sEventsAnswer {
	if ask.Buckets <= 0 {
		ask.Buckets = 40
	}
	out := &k8sEventsAnswer{At: m.At.UnixMilli(), Groups: []*k8sEventGroup{}}

	// When each event happened, as (time, how many), and what it finally said.
	type hit struct {
		at int64
		n  int
	}
	type one struct {
		e      k8sEvent
		hits   []hit
		spread int // how many are only known to lie between first and last
		since  int64
		until  int64
	}
	events := map[string]*one{}
	var order []string
	take := func(e k8sEvent, at int64) {
		x := events[e.UID]
		first, last := k8sParseTime(e.First).UnixMilli(), k8sParseTime(e.Last).UnixMilli()
		if e.First == "" {
			first = last
		}
		if x == nil {
			x = &one{}
			events[e.UID] = x
			order = append(order, e.UID)
			x.hits = append(x.hits, hit{last, 1})
			if e.Count > 1 {
				x.hits = append(x.hits, hit{first, 1})
				x.spread, x.since, x.until = e.Count-2, first, last
			}
		} else if e.Count > x.e.Count {
			x.hits = append(x.hits, hit{last, e.Count - x.e.Count})
		} else if e.Count == x.e.Count && e.Last == x.e.Last {
			x.e = e
			return
		}
		x.e = e
	}
	for _, en := range seen {
		if en.Op == jEvent && en.Event != nil {
			take(*en.Event, en.T)
		}
	}
	for _, e := range m.Events {
		take(e, 0)
	}
	// Those of the whole recording, not only of the hour the board remembers.
	known := make([]k8sEvent, 0, len(order))
	for _, id := range order {
		known = append(known, events[id].e)
	}
	startup, windows := k8sStartupEvents(m, known)

	var about *k3dRawItem
	if ask.UID != "" {
		about = m.item(ask.UID)
	}
	keep := order[:0]
	for _, id := range order {
		e := &events[id].e
		if ask.NS != nil && !ask.NS[e.Namespace] && !(e.Namespace == "" && ask.NS[""]) {
			continue
		}
		if ask.UID != "" && e.ObjUID != ask.UID && !(about != nil && e.ObjUID == "" && strings.EqualFold(e.Kind, about.Kind) && e.Name == about.Metadata.Name && e.Namespace == about.Metadata.Namespace) {
			continue
		}
		if (ask.Type != "" && !strings.EqualFold(ask.Type, e.Type)) || (ask.Match != nil && !ask.Match(e.Reason+" "+e.Kind+" "+e.Name+" "+e.Message)) {
			continue
		}
		first, last := k8sParseTime(orDefault(e.First, e.Last)).UnixMilli(), k8sParseTime(e.Last).UnixMilli()
		if (ask.From > 0 && last < ask.From) || (ask.To > 0 && first > ask.To) {
			continue
		}
		keep = append(keep, id)
		if last > 0 && (out.From == 0 || first < out.From) {
			out.From = first
		}
		out.To = max64(out.To, last)
	}
	if ask.From > 0 {
		out.From = ask.From
	}
	if ask.To > 0 {
		out.To = ask.To
	}
	out.BucketMs = max64(1, (out.To-out.From)/int64(ask.Buckets)+1)
	bucket := func(at int64) int { return int((at - out.From) / out.BucketMs) }

	groups := map[string]*k8sEventGroup{}
	for _, id := range keep {
		x := events[id]
		e := &x.e
		st := startup[id]
		key := strings.Join([]string{e.Type, e.Reason, e.Kind, e.Namespace, e.Name, strconv.FormatBool(st)}, "|")
		g := groups[key]
		if g == nil {
			g = &k8sEventGroup{Key: key, Type: e.Type, Reason: e.Reason, UID: e.ObjUID, Kind: e.Kind, NS: e.Namespace, Name: e.Name, Source: e.Source,
				Startup: st, Buckets: make([]int, ask.Buckets), texts: map[string]*k8sEventText{}}
			groups[key] = g
			out.Groups = append(out.Groups, g)
		}
		first, last := k8sParseTime(orDefault(e.First, e.Last)).UnixMilli(), k8sParseTime(e.Last).UnixMilli()
		n := 0
		put := func(at int64, c int) {
			if (ask.From > 0 && at < ask.From) || (ask.To > 0 && at > ask.To) {
				return
			}
			n += c
			if b := bucket(at); b >= 0 && b < len(g.Buckets) {
				g.Buckets[b] += c
			}
		}
		for _, h := range x.hits {
			put(h.at, h.n)
		}
		for i := 0; i < x.spread; i++ {
			put(x.since+(x.until-x.since)*int64(i+1)/int64(x.spread+1), 1)
			g.Spread = true
		}
		if n == 0 {
			// It spans the window without a known moment in it.
			n = 1
		}
		g.Count += n
		if g.First == 0 || first < g.First {
			g.First = first
		}
		if last >= g.Last {
			g.Last, g.Message, g.UID = last, k8sMaskLine(e.Message), e.ObjUID
		}
		msg := k8sMaskLine(e.Message)
		t := g.texts[msg]
		if t == nil {
			t = &k8sEventText{Text: msg}
			g.texts[msg] = t
		}
		t.Count += n
		t.Last = max64(t.Last, last)
	}
	for _, g := range out.Groups {
		if len(g.texts) > 1 {
			for _, t := range g.texts {
				g.Messages = append(g.Messages, *t)
			}
			sort.Slice(g.Messages, func(i, j int) bool {
				if g.Messages[i].Last != g.Messages[j].Last {
					return g.Messages[i].Last > g.Messages[j].Last
				}
				return g.Messages[i].Text < g.Messages[j].Text
			})
			if len(g.Messages) > 8 {
				g.Messages = g.Messages[:8]
			}
		}
		out.Max = max(out.Max, g.Count)
		switch {
		case g.Startup:
			out.Startup += g.Count
			out.StartupGroups++
		case g.Type == "Warning":
			out.Warnings += g.Count
			out.WarningGroups++
		default:
			out.Normals += g.Count
			out.NormalGroups++
		}
	}
	rank := func(g *k8sEventGroup) int {
		switch {
		case g.Startup:
			return 1
		case g.Type == "Warning":
			return 0
		}
		return 2
	}
	sort.SliceStable(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		if a.Last != b.Last {
			return a.Last > b.Last
		}
		return a.Key < b.Key
	})
	if out.Startup > 0 {
		out.Creation = windows
		var names []string
		if len(windows) == 0 {
			names = []string{"the Kubernetes cluster"}
		}
		for _, w := range windows {
			names = append(names, w.Name)
		}
		out.StartupNote = fmt.Sprintf("%s while %s %s coming up %s not counted as warnings.",
			plural(out.Startup, "1 probe failure", strconv.Itoa(out.Startup)+" probe failures"), strings.Join(names, " and "),
			plural(len(names), "was", "were"), plural(out.Startup, "is", "are"))
	}
	return out
}

func (a *App) handleK8sEvents(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	v := r.URL.Query()
	at := k8sAt(r, "at")
	m, err := s.Moment(r.Context(), at)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	ask := k8sEventAsk{UID: v.Get("uid"), From: k8sAt(r, "from"), To: k8sAt(r, "to"), Type: v.Get("type"), Buckets: min(int(k8sAt(r, "buckets")), 400)}
	if ns := v.Get("ns"); ns != "" {
		ask.NS = map[string]bool{}
		for _, n := range strings.Split(ns, ",") {
			ask.NS[strings.TrimSpace(n)] = true
		}
	}
	if t := strings.ToLower(v.Get("q")); t != "" {
		ask.Match = func(l string) bool { return strings.Contains(strings.ToLower(l), t) }
	}
	var seen []k8sEntry
	note := "The capture holds the events of the hour before it was taken, which is what Kubernetes keeps."
	if j := s.Journal(); j != nil {
		seen = j.between(0, at)
		from, _ := j.span()
		note = "Recorded since " + time.UnixMilli(from).UTC().Format("2006-01-02 15:04 UTC") + ". Of what happened before, Kubernetes keeps an hour: the first and last time, and a count."
	}
	out := k8sGroupEvents(m, seen, ask)
	out.Note = note
	writeJSON(w, http.StatusOK, out)
}
