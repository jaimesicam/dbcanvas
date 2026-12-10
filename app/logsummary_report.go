package main

// logsummary_report.go — notes and the report.
//
// A note is pinned to an incident or a line: "confirmed: the service was restarted with systemctl restart".
// It travels with the bundle and appears in the report. A note marked as the truth says what
// was actually done, which is what a lab case needs (section 8): the report flags the bundle
// as a candidate.
//
// The report is the page as Markdown: what happened, each incident's steps with the lines they
// cite, what else fits and how to settle it, the lab cases it resembles, the notes, and the
// verdict. It is what gets pasted into a ticket.

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

type lsAnnotation struct {
	ID       string  `json:"id"`
	Incident string  `json:"incident,omitempty"`
	IncFrom  float64 `json:"incFrom,omitempty"` // to find the incident again after a re-read
	IncTitle string  `json:"incTitle,omitempty"`
	Src      *int    `json:"src,omitempty"`
	Line     int     `json:"line,omitempty"`
	Text     string  `json:"text"`
	Truth    bool    `json:"truth,omitempty"` // "this is what was done"
	Created  string  `json:"created"`
}

// lsNotesFor are the notes about one incident: by id, or by where it began when the bundle
// was read again and its incidents renumbered.
func lsNotesFor(notes []lsAnnotation, inc lsIncident) []lsAnnotation {
	var out []lsAnnotation
	for _, n := range notes {
		if n.Incident == "" {
			continue
		}
		if n.Incident == inc.ID && (n.IncFrom == 0 || abs(n.IncFrom-inc.From) < 5) || n.IncFrom != 0 && abs(n.IncFrom-inc.From) < 2 && n.IncTitle == inc.Title {
			out = append(out, n)
		}
	}
	return out
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// handleLogAnnotate adds a note to a bundle, or deletes one (?delete=<id>).
func (a *App) handleLogAnnotate(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.lsOwned(w, r)
	if !ok {
		return
	}
	var body struct {
		Incident string `json:"incident"`
		Src      *int   `json:"src"`
		Line     int    `json:"line"`
		Text     string `json:"text"`
		Truth    bool   `json:"truth"`
		Delete   string `json:"delete"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if body.Delete != "" {
		keep := rec.Annotations[:0:0]
		for _, n := range rec.Annotations {
			if n.ID != body.Delete {
				keep = append(keep, n)
			}
		}
		rec.Annotations = keep
		writeJSON(w, http.StatusOK, map[string]any{"annotations": rec.Annotations})
		return
	}
	body.Text = strings.TrimSpace(body.Text)
	if body.Text == "" {
		writeErr(w, http.StatusBadRequest, "a note needs text")
		return
	}
	if len(body.Text) > 4000 {
		writeErr(w, http.StatusRequestEntityTooLarge, "a note is at most 4000 characters")
		return
	}
	if body.Incident == "" && body.Src == nil {
		writeErr(w, http.StatusBadRequest, "pin the note to an incident or a line")
		return
	}
	n := lsAnnotation{ID: fmt.Sprintf("note-%d", time.Now().UnixNano()), Incident: body.Incident, Src: body.Src,
		Line: body.Line, Text: body.Text, Truth: body.Truth, Created: time.Now().UTC().Format(time.RFC3339)}
	if body.Incident != "" && rec.bundle != nil {
		found := false
		for _, in := range lsBuildIncidents(rec.bundle) {
			if in.ID == body.Incident {
				n.IncFrom, n.IncTitle, found = in.From, in.Title, true
			}
		}
		if !found {
			writeErr(w, http.StatusNotFound, "no such incident in this bundle")
			return
		}
	}
	rec.Annotations = append(rec.Annotations, n)
	writeJSON(w, http.StatusOK, map[string]any{"annotations": rec.Annotations})
}

var lsReportFile = regexp.MustCompile(`[^A-Za-z0-9 ._-]+`)

// handleLogReport is the page as Markdown, as a download.
func (a *App) handleLogReport(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.lsOwned(w, r)
	if !ok {
		return
	}
	pub := rec.public()
	b := rec.parsed()
	if b == nil {
		writeErr(w, http.StatusNotFound, "no such bundle")
		return
	}
	md := lsReport(pub, b)
	name := strings.Join(strings.Fields(lsReportFile.ReplaceAllString(pub.Label, " ")), " ")
	if name == "" {
		name = "log summary"
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.md"`, name))
	w.Write([]byte(md))
}

func lsReport(rec lsBundleRec, b *lsBundle) string {
	var sb strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&sb, format, args...) }
	node := func(i int) string { return lsNode(b, i) }
	src := map[int]lsSource{}
	for _, s := range b.Sources {
		src[s.Idx] = s
	}
	p("# Log Summary: %s\n\n", rec.Label)
	p("Read %s. Times are UTC. Every claim below names the lines it rests on; a ⌀ is a record that is absent.\n\n", rec.Created)

	truth := false
	for _, n := range rec.Annotations {
		truth = truth || n.Truth
	}
	if truth {
		p("> A note below says what was actually done: this bundle is a candidate lab case.\n\n")
	}

	p("## Sources\n\n| Node | Source | Engine | Covers | Lines |\n|---|---|---|---|---|\n")
	for _, s := range b.Sources {
		covers := "—"
		if s.FirstTS > 0 {
			covers = lsClock(s.FirstTS) + " → " + lsClock(s.LastTS)
		}
		status := ""
		if s.Status != "" {
			status = " (" + s.Status + ")"
		}
		p("| %s | %s%s | %s | %s | %d |\n", lsOr(s.Node, "—"), s.Name, status, s.Engine, covers, s.Lines)
	}
	p("\n")

	incs := lsBuildIncidents(b)
	p("## What happened\n\n")
	if len(incs) == 0 {
		p("Nothing that adds up to an incident.\n\n")
	}
	for _, in := range incs {
		p("### %s %s\n\n", lsReportMark(in.Sev), in.Title)
		p("%s → %s (%s) · %s", lsClock(in.From), lsClock(in.To), lsDur(in.To-in.From), lsOr(in.Kind, "inferred"))
		if in.Confidence != "" && in.Confidence != in.Kind {
			p(", %s", in.Confidence)
		}
		p("\n\n%s\n\n", in.Summary)
		for _, st := range in.Steps {
			mark := ""
			if st.Kind == "absent" {
				mark = "⌀ "
			}
			where := fmt.Sprintf("%s line %d", src[st.Src].Name, st.Line)
			if st.Kind == "absent" {
				where = "not in " + src[st.Src].Name
			}
			p("- %s %s: %s%s (%s)", lsStamp(st.TS), node(st.Src), mark, st.Label, where)
			if st.Text != "" && st.Kind == "absent" {
				p(" — %s", st.Text)
			}
			p("\n")
		}
		if len(in.Alternatives) > 0 {
			p("\n**What else fits:** %s.\n", strings.Join(in.Alternatives, "; "))
		}
		if len(in.Settle) > 0 {
			p("\n**Settle it:**\n\n```\n%s\n```\n", strings.Join(in.Settle, "\n"))
		}
		if len(in.Missing) > 0 {
			p("\n**Missing here:** %s.\n", strings.Join(in.Missing, "; "))
		}
		for _, s := range in.Similar {
			p("\n**Looks like lab case %s** (%.0f%% alike): %s.\n", s.Case, s.Score*100, strings.Join(s.Truth, "; "))
		}
		if notes := lsNotesFor(rec.Annotations, in); len(notes) > 0 {
			p("\n**Notes:**\n\n")
			for _, n := range notes {
				t := ""
				if n.Truth {
					t = " *(what was done)*"
				}
				p("- %s%s\n", n.Text, t)
			}
		}
		p("\n")
	}

	var lineNotes []lsAnnotation
	for _, n := range rec.Annotations {
		if n.Incident == "" && n.Src != nil {
			lineNotes = append(lineNotes, n)
		}
	}
	if len(lineNotes) > 0 {
		sort.SliceStable(lineNotes, func(i, j int) bool {
			return *lineNotes[i].Src < *lineNotes[j].Src || *lineNotes[i].Src == *lineNotes[j].Src && lineNotes[i].Line < lineNotes[j].Line
		})
		p("## Notes on lines\n\n")
		for _, n := range lineNotes {
			t := ""
			if n.Truth {
				t = " *(what was done)*"
			}
			p("- %s line %d: %s%s\n", src[*n.Src].Name, n.Line, n.Text, t)
		}
		p("\n")
	}

	p("## Verdict\n\n")
	var whole []lsFinding
	for _, f := range b.Finding {
		if f.At == 0 {
			whole = append(whole, f)
			continue
		}
		p("- **%s · %s** %s — %s", lsReportSev(f.Sev), lsOr(f.Kind, "inferred"), f.Title, f.Detail)
		if f.Advice != "" {
			p(" *%s*", f.Advice)
		}
		p("\n")
	}
	if len(whole) > 0 {
		p("\n### About the whole bundle\n\n")
		for _, f := range whole {
			p("- **%s** %s — %s\n", lsReportSev(f.Sev), f.Title, f.Detail)
		}
	}
	return sb.String()
}

func lsReportMark(sev string) string {
	switch sev {
	case lsSevBad:
		return "✕"
	case lsSevWarn:
		return "!"
	case lsSevOK:
		return "✓"
	}
	return "·"
}

func lsReportSev(sev string) string {
	switch sev {
	case lsSevBad:
		return "Bad"
	case lsSevWarn:
		return "Warning"
	case lsSevOK:
		return "Good"
	}
	return "Background"
}
