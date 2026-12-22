package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// coreinvestigation.go — "Send to an investigation" on the Core dump page (spec section 9; the
// mockup's button beside "Compare with another core"). What the page shows of a core goes into an
// investigation (cases.go) as evidence items like any other: the verdict, chosen readers' sections,
// a wait-graph root's chain. Each item is text, of medium core-dump, carries the time the core was
// taken as its window (UTC, so it joins the investigation's clock) and a link back to the core's
// view (caseItem.Link), which the Investigations page opens.
//
// Masked values stay masked and lose their Reveal refs (coreRefStrip): an investigation is
// exported, reported and shared; a revealed value never goes into one.

type coreToCaseReq struct {
	CaseID   int64  `json:"caseId"` // 0: a new investigation
	Title    string `json:"title"`  // of a new one
	Node     string `json:"node"`   // the core's node as the page names it (pxc-1), for the item's node
	Verdict  bool   `json:"verdict"`
	Sections []struct {
		Reader  string `json:"reader"`
		Section *int   `json:"section"` // absent: every section of the reader
	} `json:"sections"`
	Roots []string `json:"roots"`
}

// POST /api/gdb/cores/{core}/investigation
func (a *App) handleCoreToCase(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req coreToCaseReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	if !req.Verdict && len(req.Sections) == 0 && len(req.Roots) == 0 {
		writeErr(w, http.StatusBadRequest, "nothing to send: choose the verdict, sections or roots")
		return
	}
	if req.CaseID != 0 {
		if _, err := a.store.CaseGet(u.ID, req.CaseID); err != nil {
			writeErr(w, http.StatusNotFound, "no such investigation")
			return
		}
	}
	tgt, cs, ok := a.coreContext(w, r)
	if !ok {
		return
	}
	envs := cs.envelopes()
	waits := mergeCoreWaits(envs)
	v := buildCoreVerdict(coreVerdictInput{Envs: envs, Waits: waits, Engine: coreEngineOf(tgt.Product)})
	reg, _ := coreReaders()
	ups, missing := coreCaseUploads(cs.id, firstNonEmpty(req.Node, tgt.Label), v, envs, waits, reg, req)
	if len(ups) == 0 {
		writeErr(w, http.StatusConflict, "nothing to send yet: "+strings.Join(missing, "; "))
		return
	}
	cid := req.CaseID
	if cid == 0 {
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = fmt.Sprintf("Core %s on %s", cs.id.Core, firstNonEmpty(req.Node, tgt.Label, cs.id.NodeID))
		}
		if len(title) > caseMaxTitle {
			title = title[:caseMaxTitle]
		}
		c := caseRecord{Title: title, Notes: "Evidence from the core dump " + cs.id.Core + " (" + cs.id.String() + ").",
			Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}}
		id, err := a.store.CaseCreate(u.ID, c)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		cid = id
	}
	added, skipped, err := a.caseAdd(u, cid, ups, "", []string{"core-dump"})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"caseId": cid, "added": coreNonNil(added),
		"skipped": coreNonNil(append(skipped, missing...))})
}

// coreCaseUploads builds the items: one for the verdict, one per chosen section (or per reader,
// all its sections), one per root's chain. missing names what was asked for and is not there.
func coreCaseUploads(id coreID, node string, v coreVerdict, envs []*coreEnvelope, waits *coreWaits, reg *coreRegistry, req coreToCaseReq) (ups []caseUpload, missing []string) {
	facts := coreCaseFacts(v, node)
	base := caseSlug(id.Core)
	if base == "" {
		base = "core"
	}
	where := id.Core
	if node != "" {
		where += " on " + node
	}
	link := func(view, reader, root, what string) *caseLink {
		return &caseLink{Kind: "core", Core: id.String(), View: view, Reader: reader, Root: root, Label: where + ", " + what}
	}
	head := func(what string) string {
		return fmt.Sprintf("Core dump %s — %s\nCore: %s\n", where, what, id.String()) + coreCaseTakenLine(v) + "\n"
	}
	if req.Verdict {
		var b strings.Builder
		b.WriteString(head("verdict"))
		b.WriteString(coreVerdictText(v))
		f := facts
		f.Summary = v.Headline
		ups = append(ups, caseUpload{Name: base + "-verdict.txt", Data: []byte(coreRefStrip(b.String())), Medium: medCore, Facts: &f,
			Link: link("overview", "", "", "Overview")})
	}
	byID := map[string]*coreEnvelope{}
	for _, e := range envs {
		byID[e.Reader] = e
	}
	for _, s := range req.Sections {
		e := byID[s.Reader]
		if e == nil {
			missing = append(missing, s.Reader+" (not read on this core yet)")
			continue
		}
		view, title := "overview", s.Reader
		if reg != nil {
			if rd := reg.get(s.Reader); rd != nil {
				if rd.View != "" && rd.View != "stack" {
					view = rd.View
				}
				if rd.Title != "" {
					title = rd.Title
				}
			}
		}
		var parts []string
		name := base + "-" + caseSlug(s.Reader)
		what := title
		if s.Section != nil {
			if *s.Section < 0 || *s.Section >= len(e.Sections) {
				missing = append(missing, fmt.Sprintf("%s section %d (it has %d)", s.Reader, *s.Section, len(e.Sections)))
				continue
			}
			t := coreSectionText(e.Sections[*s.Section])
			parts = append(parts, t)
			if st := coreSectionTitle(e.Sections[*s.Section]); st != "" {
				what = title + ": " + st
				name += "-" + caseSlug(st)
			} else {
				name += "-" + strconv.Itoa(*s.Section)
			}
		} else {
			for _, sec := range e.Sections {
				parts = append(parts, coreSectionText(sec))
			}
		}
		if len(e.Errors) > 0 {
			parts = append(parts, "Partial: "+strings.Join(e.Errors, "; "))
		}
		f := facts
		f.Summary = what
		data := head(what+" ("+s.Reader+")") + strings.Join(parts, "\n\n") + "\n"
		l := link(view, s.Reader, "", what)
		if s.Section != nil {
			n := *s.Section
			l.Section = &n
		}
		ups = append(ups, caseUpload{Name: name + ".txt", Data: []byte(coreRefStrip(data)), Medium: medCore, Facts: &f, Link: l})
	}
	for _, root := range req.Roots {
		t, label := coreRootChainText(waits, root)
		if t == "" {
			missing = append(missing, "root "+root+" (not in the wait graph)")
			continue
		}
		f := facts
		f.Summary = "what waits on " + label
		data := head("what waits on "+label) + t
		ups = append(ups, caseUpload{Name: base + "-waits-" + caseSlug(root) + ".txt", Data: []byte(coreRefStrip(data)), Medium: medCore, Facts: &f,
			Link: link("waits", "", root, "Waits: "+label)})
	}
	return ups, missing
}

// coreCaseFacts: the core's time as the item's window, on UTC (the readers' bounds are UTC).
func coreCaseFacts(v coreVerdict, node string) caseFacts {
	f := caseFacts{Name: node}
	lo, hi := coreUnixTS(v.Time.NowLower), coreUnixTS(v.Time.NowUpper)
	if lo == 0 {
		lo = hi
	}
	if hi == 0 {
		hi = lo
	}
	if lo > 0 {
		f.OwnFrom, f.OwnTo, f.Zone, f.ZoneOK, f.ZoneHow = lo, hi, "Z", true, "the core's time bounds, read in UTC"
	}
	return f
}

func coreUnixTS(s string) int64 {
	if t, ok := coreParseTS(s); ok {
		return t.Unix()
	}
	return 0
}

func coreCaseTakenLine(v coreVerdict) string {
	switch {
	case v.Time.NowLower != "" && v.Time.NowUpper != "" && v.Time.NowLower != v.Time.NowUpper:
		return "Taken between " + v.Time.NowLower + " and " + v.Time.NowUpper + "\n"
	case firstNonEmpty(v.Time.NowUpper, v.Time.NowLower) != "":
		return "Taken at " + firstNonEmpty(v.Time.NowUpper, v.Time.NowLower) + "\n"
	}
	return ""
}

// coreVerdictText is the verdict as a person reads it: the paragraph with each clause's evidence,
// the tiles, the time line's events, the roots.
func coreVerdictText(v coreVerdict) string {
	var b strings.Builder
	if v.Headline != "" {
		b.WriteString(v.Headline + "\n\n")
	}
	if v.Class != "" {
		fmt.Fprintf(&b, "Class: %s\n", v.Class)
	}
	for _, c := range v.Paragraph {
		b.WriteString("- " + c.Text)
		if c.Evidence != "" {
			b.WriteString("  [" + c.Evidence + "]")
		}
		b.WriteString("\n")
	}
	if len(v.Tiles) > 0 {
		b.WriteString("\n")
		for _, t := range v.Tiles {
			fmt.Fprintf(&b, "%s: %s", t.Label, t.Value)
			if t.Sub != "" {
				b.WriteString(" (" + t.Sub + ")")
			}
			b.WriteString("\n")
		}
	}
	if len(v.Time.Events) > 0 {
		b.WriteString("\nTime line\n")
		for _, e := range v.Time.Events {
			fmt.Fprintf(&b, "%s  %s\n", e.TS, e.Label)
		}
	}
	if len(v.Roots) > 0 {
		b.WriteString("\nRoots of the wait graph\n")
		for _, r := range v.Roots {
			fmt.Fprintf(&b, "%s: %d behind it\n", firstNonEmpty(r.Label, r.ID), r.Behind)
		}
	}
	if len(v.Readers) > 0 {
		b.WriteString("\nFrom the readers: " + strings.Join(v.Readers, ", ") + "\n")
	}
	return b.String()
}

// ---------------------------------------------------------------- sections as text

type coreSecCell struct {
	Value json.RawMessage `json:"value"`
	State string          `json:"state"`
	Why   string          `json:"why"`
}

func coreSectionTitle(raw json.RawMessage) string {
	var s struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(raw, &s)
	return s.Title
}

// coreCellText is one value as the page's "copy as text" writes it (coreModel.js sectionAsText).
func coreCellText(raw json.RawMessage) (string, string) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		_, hv := obj["value"]
		_, hs := obj["state"]
		if hv || hs {
			var c coreSecCell
			_ = json.Unmarshal(raw, &c)
			return coreValText(c.Value), c.State
		}
	}
	return coreValText(raw), "read"
}

func coreValText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		out := make([]string, 0, len(arr))
		for _, x := range arr {
			out = append(out, coreValText(x))
		}
		return strings.Join(out, ", ")
	}
	return string(raw)
}

// coreSectionText is a section as text: its title, then the text, the label/value pairs or the
// table with its columns.
func coreSectionText(raw json.RawMessage) string {
	var s struct {
		Kind    string `json:"kind"`
		Title   string `json:"title"`
		Text    string `json:"text"`
		Items   []json.RawMessage
		Columns []struct {
			Key   string `json:"key"`
			Label string `json:"label"`
		} `json:"columns"`
		Rows []map[string]json.RawMessage `json:"rows"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return string(raw)
	}
	head := ""
	if s.Title != "" {
		head = s.Title + "\n"
	}
	switch s.Kind {
	case "text":
		return head + s.Text
	case "kv":
		type kv struct{ l, v string }
		var rows []kv
		w := 0
		for _, it := range s.Items {
			var i struct {
				Label string          `json:"label"`
				Value json.RawMessage `json:"value"`
				State string          `json:"state"`
				Why   string          `json:"why"`
			}
			_ = json.Unmarshal(it, &i)
			val := coreValText(i.Value)
			switch i.State {
			case "absent":
				val = "(absent"
				if i.Why != "" {
					val += ": " + i.Why
				}
				val += ")"
			case "inferred":
				val += "  (inferred)"
			}
			rows = append(rows, kv{i.Label, val})
			if len(i.Label) > w {
				w = len(i.Label)
			}
		}
		var b strings.Builder
		b.WriteString(head)
		for i, r := range rows {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(strings.TrimRight(fmt.Sprintf("%-*s  %s", w, r.l, r.v), " "))
		}
		return b.String()
	case "table":
		cols := s.Columns
		cells := make([][]string, len(s.Rows))
		w := make([]int, len(cols))
		for i, c := range cols {
			w[i] = len(firstNonEmpty(c.Label, c.Key))
		}
		for ri, row := range s.Rows {
			cells[ri] = make([]string, len(cols))
			for ci, c := range cols {
				t, st := coreCellText(row[c.Key])
				if st == "absent" {
					t = "—"
				}
				t = strings.ReplaceAll(t, "\n", " ")
				cells[ri][ci] = t
				if len(t) > w[ci] {
					w[ci] = len(t)
				}
			}
		}
		line := func(vals []string) string {
			parts := make([]string, len(vals))
			for i, v := range vals {
				parts[i] = fmt.Sprintf("%-*s", w[i], v)
			}
			return strings.TrimRight(strings.Join(parts, "  "), " ")
		}
		hd := make([]string, len(cols))
		for i, c := range cols {
			hd[i] = firstNonEmpty(c.Label, c.Key)
		}
		out := []string{line(hd)}
		for _, r := range cells {
			out = append(out, line(r))
		}
		if len(cells) == 0 {
			out = append(out, "(none)")
		}
		return head + strings.Join(out, "\n")
	}
	return head + string(raw)
}

// ---------------------------------------------------------------- a root's chain

// coreRootChainText is everything that waits on a root, directly or through others, one line per
// wait, indented by depth; and the root's own label.
func coreRootChainText(w *coreWaits, root string) (string, string) {
	if w == nil {
		return "", ""
	}
	nodes := map[string]coreNode{}
	for _, n := range w.Nodes {
		nodes[n.ID] = n
	}
	rn, ok := nodes[root]
	var rr *coreRoot
	for i := range w.Roots {
		if w.Roots[i].ID == root {
			rr = &w.Roots[i]
		}
	}
	if !ok && rr == nil {
		return "", ""
	}
	name := func(id string) string {
		n, ok := nodes[id]
		if !ok {
			return id
		}
		s := firstNonEmpty(n.Label, n.ID)
		if n.Sub != "" {
			s += " (" + n.Sub + ")"
		}
		if n.Doing != "" {
			s += " — " + n.Doing
		}
		return s
	}
	label := firstNonEmpty(rn.Label, root)
	if rr != nil {
		label = firstNonEmpty(rr.Label, label)
	}
	// who waits on whom: to → edges from waiters; and what an object is held by
	into := map[string][]coreEdge{}
	for _, e := range w.Edges {
		into[e.To] = append(into[e.To], e)
	}
	heldBy := map[string][]string{}
	for _, h := range w.Holds {
		heldBy[h.To] = append(heldBy[h.To], h.From)
	}
	var b strings.Builder
	b.WriteString(name(root) + "\n")
	if rr != nil {
		fmt.Fprintf(&b, "%d wait behind it (%d directly)", rr.Behind, rr.Direct)
		if rr.LongestS != nil {
			fmt.Fprintf(&b, "; the longest for %.1f s", *rr.LongestS)
		}
		b.WriteString("\n")
		for _, e := range rr.WaitsOn {
			fmt.Fprintf(&b, "it waits on %s (%s)%s\n", firstNonEmpty(e.Object, e.To), e.Kind, coreSince(e.SinceS))
		}
		if len(rr.Holds) > 0 {
			b.WriteString("it holds " + strings.Join(rr.Holds, ", ") + "\n")
		}
		if len(rr.Cycle) > 0 {
			b.WriteString("deadlock: " + strings.Join(rr.Cycle, " → ") + "\n")
		}
	}
	b.WriteString("\nWaiting on it\n")
	seen := map[string]bool{root: true}
	n := 0
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		targets := []string{id}
		// an object a session holds: waits on the object are waits on the session
		for obj, hs := range heldBy {
			for _, h := range hs {
				if h == id {
					targets = append(targets, obj)
				}
			}
		}
		sort.Strings(targets[1:])
		for _, t := range targets {
			es := append([]coreEdge(nil), into[t]...)
			sort.Slice(es, func(i, j int) bool { return es[i].From < es[j].From })
			for _, e := range es {
				if seen[e.From] || n >= 500 {
					continue
				}
				seen[e.From] = true
				n++
				obj := e.Object
				if obj == "" && t != id {
					obj = t
				}
				if obj != "" {
					obj = " on " + obj
				}
				fmt.Fprintf(&b, "%s%s waits [%s]%s%s\n", strings.Repeat("  ", depth+1), name(e.From), e.Kind, obj, coreSince(e.SinceS))
				walk(e.From, depth+1)
			}
		}
	}
	walk(root, 0)
	if n == 0 {
		b.WriteString("  (nothing)\n")
	}
	return b.String(), label
}

func coreSince(s *float64) string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf(" for %.1f s", *s)
}
