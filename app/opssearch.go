package main

import (
	"bytes"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// opssearch.go: the search of a capture: names, YAML, events, logs and every other file, grouped by the
// kind of what holds them, each hit at its line.
//
// The archive is searched as it was written and a line is masked before it counts: a line whose match
// was in what the mask took away is no hit, so a search cannot be used to try passwords.

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/search", Group: gOpSum, Handler: m((*App).handleOpsSearch),
		Summary: `Search a capture's object names, YAML, events, logs and files: ?src=, ?q= (words that must be on one line, "in quotes" for a phrase), ?cluster=, ?group= for all of one group.`})
}

// opsWords are the parts of a query, in lower case: words, and phrases in quotes.
func opsWords(q string) (out []string) {
	for i, part := range strings.Split(q, `"`) {
		if i%2 == 1 {
			if strings.TrimSpace(part) != "" {
				out = append(out, opsFoldCase(part))
			}
			continue
		}
		for _, w := range strings.Fields(part) {
			out = append(out, opsFoldCase(w))
		}
	}
	return out
}

func opsFoldCase(s string) string { return string(opsFoldCaseBytes([]byte(s))) }

// opsFoldCaseBytes lowers the ASCII letters only, so that every byte keeps its place.
func opsFoldCaseBytes(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if c-'A' < 26 {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

func opsHasAll(lower []byte, words []string) bool {
	for _, w := range words {
		if !bytes.Contains(lower, []byte(w)) {
			return false
		}
	}
	return true
}

// opsVerified is how many hits of a file are masked to make sure of them, half of them its first and half
// its last. A text with more hits than that is a common word, not somebody's password.
const opsVerified = 80

// opsFind gives the lines of a file that hold every word, between first and last (0: no bound). Where
// there are more than limit, the last ones are kept: in a log the newest.
func (c *opsCase) opsFind(name string, words []string, first, last, limit int) (lines []int, total int, more bool) {
	lines = []int{}
	d := c.opsDoc(name)
	if len(words) == 0 || d.lines() == 0 {
		return lines, 0, false
	}
	first = max(first, 1)
	if last <= 0 || last > d.lines() {
		last = d.lines()
	}
	if first > last {
		return lines, 0, false
	}
	base, end := d.at[first-1], len(d.data)
	if last < d.lines() {
		end = d.at[last]
	}
	low := opsFoldCaseBytes(d.data[base:end])
	long := words[0]
	for _, w := range words {
		if len(w) > len(long) {
			long = w
		}
	}
	needle := []byte(long)
	for pos := 0; pos < len(low); {
		i := bytes.Index(low[pos:], needle)
		if i < 0 {
			break
		}
		n := d.lineAt(base + pos + i)
		from, to := d.at[n-1]-base, len(low)
		if n < d.lines() {
			to = min(to, d.at[n]-base)
		}
		if len(words) == 1 || opsHasAll(low[from:to], words) {
			lines = append(lines, n)
		}
		pos = to
	}
	for i := range lines {
		if i >= opsVerified/2 && i < len(lines)-opsVerified/2 {
			continue
		}
		if !c.opsHitStands(name, lines[i], words) {
			lines[i] = 0
		}
	}
	lines = slices.DeleteFunc(lines, func(n int) bool { return n == 0 })
	total = len(lines)
	if total > limit {
		lines, more = lines[total-limit:], true
	}
	return lines, total, more
}

// opsHitStands says whether a line still holds the words once it is masked. An operator writes whole objects
// into one line: there the part around each word is masked first, which nearly always answers it.
func (c *opsCase) opsHitStands(name string, n int, words []string) bool {
	const near = 400
	if d := c.opsDoc(name); !d.whole {
		if raw := d.raw(n); len(raw) > 4*near {
			low, ok := opsFoldCaseBytes(raw), true
			for _, w := range words {
				i := bytes.Index(low, []byte(w))
				if ok = i >= 0; !ok {
					break
				}
				part := opsMaskLines(name, raw[max(0, i-near):min(len(raw), i+len(w)+near)])
				if ok = len(part) > 0 && strings.Contains(opsFoldCase(part[0]), w); !ok {
					break
				}
			}
			if ok {
				return true
			}
		}
	}
	return opsHasAll(opsFoldCaseBytes([]byte(c.opsLine(name, n))), words)
}

// ---------------------------------------------------------------- the answer

type opsHit struct {
	Obj   *opsRef   `json:"obj,omitempty"`
	File  string    `json:"file,omitempty"`
	Line  int       `json:"line,omitempty"` // where it opens: the last of Lines in a log, the first elsewhere
	State string    `json:"state,omitempty"`
	Tone  string    `json:"tone,omitempty"`
	What  string    `json:"what,omitempty"`
	N     int       `json:"n,omitempty"` // lines that match
	Lines []opsLine `json:"lines"`

	system bool
	rank   int
}

type opsHitGroup struct {
	ID    string   `json:"id"` // "name", "yaml:Pod", "events", "log", "file"
	Label string   `json:"label"`
	Total int      `json:"total"` // hits: objects or files
	Lines int      `json:"lines"` // and the lines in them
	Hits  []opsHit `json:"hits"`
}

type opsFound struct {
	Q      string        `json:"q"`
	Words  []string      `json:"words"`
	Groups []opsHitGroup `json:"groups"`
	Total  int           `json:"total"`
	Files  int           `json:"files"` // searched
	Note   string        `json:"note,omitempty"`
}

const (
	opsGroupShow = 6
	opsHitLines  = 3
)

func (c *opsCase) opsSearch(q, pick, only string) *opsFound {
	out := &opsFound{Q: q, Words: opsWords(q), Groups: []opsHitGroup{}}
	if len(out.Words) == 0 {
		out.Words = []string{}
		return out
	}
	longest := 0
	for _, w := range out.Words {
		longest = max(longest, len(w))
	}
	groups := map[string]*opsHitGroup{}
	put := func(id, label string, h opsHit) {
		if only != "" && id != only {
			return
		}
		g := groups[id]
		if g == nil {
			g = &opsHitGroup{ID: id, Label: label}
			groups[id] = g
		}
		if h.Lines == nil {
			h.Lines = []opsLine{}
		}
		g.Total++
		g.Lines += h.N
		g.Hits = append(g.Hits, h)
	}

	// Names: "pod pxc-1" and "demo-db/cluster1" find what they say.
	state := func(o *opsObj) (string, string) {
		st := c.opsStandOf(o)
		return st.state, st.tone
	}
	if only == "" || only == "name" {
		for _, o := range c.Objs {
			if !opsIn(c.pickOf[k8sUID(o.k3dRawItem)], pick) {
				continue
			}
			name := opsFoldCase(o.Metadata.Name)
			full := opsFoldCase(o.Kind + " " + o.Metadata.Namespace + "/" + o.Metadata.Name)
			if !opsHasAll([]byte(full), out.Words) || !slices.ContainsFunc(out.Words, func(w string) bool { return strings.Contains(name, w) || strings.Contains(w, "/") }) {
				continue
			}
			h := opsHit{Obj: o.Ref(), File: o.File, Line: o.Line, system: opsIsSystem(o), rank: 10*opsKindRank(o.Kind) + 3}
			h.State, h.Tone = state(o)
			for _, w := range out.Words {
				if name == w {
					h.rank -= 100
				} else if strings.HasPrefix(name, w) {
					h.rank--
				}
			}
			put("name", "Objects by name", h)
		}
	}
	if longest < 2 {
		out.Note = "One letter finds names only. Type two or more to search YAML, logs and files."
	} else {
		for _, name := range sortedFileNames(c.Files) {
			c.opsSearchFile(name, out, pick, only, put, state)
		}
	}

	order := func(id string) int {
		switch id {
		case "name":
			return 0
		case "events":
			return 2
		case "log":
			return 3
		case "file":
			return 30
		case "yaml:CustomResourceDefinition": // long texts about every word there is
			return 40
		}
		if n := opsKindRank(strings.TrimPrefix(id, "yaml:")); n > 0 {
			return 3 + n
		}
		return 1
	}
	for _, g := range groups {
		sort.SliceStable(g.Hits, func(i, j int) bool {
			a, b := g.Hits[i], g.Hits[j]
			if a.system != b.system {
				return b.system
			}
			if a.rank != b.rank {
				return a.rank < b.rank
			}
			return a.N > b.N
		})
		out.Total += g.Total
		if show := opsGroupShow; only == "" && len(g.Hits) > show {
			g.Hits = g.Hits[:show]
		} else if len(g.Hits) > 500 {
			g.Hits = g.Hits[:500]
		}
		// The lines themselves only for what is shown.
		for i := range g.Hits {
			for j := range g.Hits[i].Lines {
				l := &g.Hits[i].Lines[j]
				l.Text = opsAroundWord(c.opsLine(g.Hits[i].File, l.N), out.Words, 260)
			}
		}
		out.Groups = append(out.Groups, *g)
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		if x, y := order(a.ID), order(b.ID); x != y {
			return x < y
		}
		return a.ID < b.ID
	})
	return out
}

// opsSearchFile searches one file, and gives its lines to the objects or the pod they belong to.
func (c *opsCase) opsSearchFile(name string, out *opsFound, pick, only string, put func(id, label string, h opsHit), state func(*opsObj) (string, string)) {
	f := c.opsFileOf(name)
	if f.Kind == "copy" || f.Size == 0 {
		return
	}
	id := map[string]string{"log": "log", "events": "events"}[f.Kind]
	if id == "" {
		id = "file"
	}
	objs := c.byFile[name]
	if len(objs) > 0 {
		id = "yaml:" + objs[0].Kind
	}
	if only != "" && only != id && (len(objs) == 0 || !strings.HasPrefix(only, "yaml:")) {
		return
	}
	ns, _, _ := strings.Cut(name, "/")
	if len(objs) == 0 {
		ref := f.Obj
		if ref == nil && strings.Contains(name, "/") {
			ref = &opsRef{Kind: "Namespace", NS: ns}
		}
		if ref != nil && !opsIn(c.ClusterOf(ref), pick) {
			return
		}
	}
	out.Files++
	if bytes.IndexByte(c.Files[name][:min(len(c.Files[name]), 8000)], 0) >= 0 {
		return
	}
	lines, total, _ := c.opsFind(name, out.Words, 0, 0, opsHitsMax)
	if total == 0 {
		return
	}
	some := func(l []int, newest bool) (show []opsLine) {
		if newest {
			l = l[max(0, len(l)-opsHitLines):]
		} else {
			l = l[:min(len(l), opsHitLines)]
		}
		for _, n := range l {
			show = append(show, opsLine{N: n})
		}
		return show
	}
	if len(objs) == 0 {
		h := opsHit{Obj: f.Obj, File: name, N: total, Lines: some(lines, f.Kind == "log"), What: f.What, system: isSystemNamespace(ns)}
		h.Line = h.Lines[0].N
		if f.Kind == "log" {
			h.Line = h.Lines[len(h.Lines)-1].N
		}
		label := map[string]string{"log": "Logs", "events": "Events", "file": "Other files"}[id]
		put(id, label, h)
		return
	}
	at := 0
	for i := 0; i < len(lines); {
		for at < len(objs) && objs[at].End < lines[i] {
			at++
		}
		if at == len(objs) {
			break
		}
		j := i
		for j < len(lines) && lines[j] <= objs[at].End {
			j++
		}
		o := objs[at]
		if j > i && lines[i] >= o.Line && opsIn(c.pickOf[k8sUID(o.k3dRawItem)], pick) {
			h := opsHit{Obj: o.Ref(), File: name, Line: lines[i], N: j - i, Lines: some(lines[i:j], false), system: opsIsSystem(o)}
			h.State, h.Tone = state(o)
			put("yaml:"+o.Kind, "In the YAML of "+opsPlural(o.Kind), h)
		}
		i = max(j, i+1)
	}
}

// opsAroundWord is the part of a line around the first of the words.
func opsAroundWord(t string, words []string, n int) string {
	t = strings.TrimSpace(t)
	if len(t) <= n {
		return t
	}
	low, at := opsFoldCase(t), len(t)
	for _, w := range words {
		if i := strings.Index(low, w); i >= 0 && i < at {
			at = i
		}
	}
	if at == len(t) {
		at = 0
	}
	return opsAround(t, t[at:], n)
}

func (a *App) handleOpsSearch(w http.ResponseWriter, r *http.Request) {
	if c, ok := a.opsFor(w, r); ok {
		a.opsServeSearch(c, w, r)
	}
}

func (a *App) opsServeSearch(c *opsCase, w http.ResponseWriter, r *http.Request) {
	// The page asks as soon as the field is entered: the YAML is masked while the words are typed.
	go opsMemo(c, "searchwarm", func() bool {
		for name := range c.Files {
			if c.opsDoc(name).whole {
				c.opsLine(name, 1)
			}
		}
		return true
	})
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 300 {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("a search takes at most 300 characters, and this is %d", len(q)))
		return
	}
	writeJSON(w, http.StatusOK, c.opsSearch(q, c.opsPick(r), r.URL.Query().Get("group")))
}
