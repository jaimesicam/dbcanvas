package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// opsnote.go: what a capture says as a note for a case: the account, the problems with their chains, what
// to do and what to ask for. Markdown, with names only. The same pieces, with the excerpts and the rest of
// the capture, make the report (opsreport.go).

// opsOutTime is a moment in full: a note is read on another day, in another zone.
func opsOutTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04") + " UTC"
}

func opsOutPlace(ct opsCite) string {
	if ct.File == "" || ct.Line <= 0 {
		return ct.File
	}
	return fmt.Sprintf("%s:%d", ct.File, ct.Line)
}

// opsOutStop ends a text with a full stop.
func opsOutStop(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s[len(s)-1:], ".!?:") {
		return s
	}
	return s + "."
}

// opsOutSentence is a text as a sentence. A name at its beginning (cluster1-pxc-0, innodb_…) keeps its letters.
func opsOutSentence(s string) string {
	s = opsOutStop(s)
	word, _, _ := strings.Cut(s, " ")
	if strings.ContainsAny(strings.TrimRight(word, ".,:"), "-_/.:=0123456789") {
		return s
	}
	return k8sUpper(s)
}

// opsOutAfter is a text that goes on after a colon: a small letter, unless it begins with a name.
func opsOutAfter(s string) string {
	word, _, _ := strings.Cut(strings.TrimSpace(s), " ")
	switch word {
	case "A", "An", "Each", "How", "If", "It", "Its", "The", "What", "When", "Where", "Whether", "Which", "Who", "Why":
		return strings.ToLower(word[:1]) + opsOutStop(s)[1:]
	}
	return opsOutStop(s)
}

func opsOutSeverity(s string) string {
	return map[string]string{"critical": "Critical", "warning": "Warning", "note": "Note"}[s]
}

func opsOutTrust(s opsStep) string {
	switch s.Trust {
	case opsInferred:
		if s.Rule != "" {
			return "inferred, by the rule " + s.Rule
		}
		return "inferred"
	case opsMissing:
		return "not in the capture"
	}
	return "recorded"
}

func opsOutObj(r *opsRef) string {
	if r == nil {
		return ""
	}
	s := r.Kind + " " + strings.TrimPrefix(r.NS+"/"+r.Name, "/")
	if r.Container != "" {
		s += ", container " + r.Container
	}
	return s
}

// opsOutSince is a problem's time.
func opsOutSince(p *opsProblem, captured int64) string {
	now := "over at the capture"
	if p.Now {
		now = "still so at the capture"
	}
	switch {
	case p.Stake == opsStakeDeadline && p.Since > captured:
		return "due " + opsOutTime(p.Since)
	case p.Since > 0:
		return "since " + opsOutTime(p.Since) + ", " + now
	case p.SinceHow != "":
		return p.SinceHow + ", " + now
	}
	return now
}

// opsOutSplit are the problems to report and those somebody set aside.
func opsOutSplit(l []*opsProblem) (on, aside []*opsProblem) {
	for _, p := range l {
		if p.Aside != nil {
			aside = append(aside, p)
		} else {
			on = append(on, p)
		}
	}
	return on, aside
}

// opsOutLoose are the findings no problem explains.
func opsOutLoose(r *opsReport) (out []*opsFinding) {
	told := map[string]bool{}
	for _, p := range r.Problems {
		for _, id := range p.Explains {
			told[id] = true
		}
	}
	for _, f := range r.Findings {
		if !told[f.ID] {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return opsSeverityRank[out[i].Severity] < opsSeverityRank[out[j].Severity] })
	return out
}

// opsOutCluster is the label of a cluster by its id.
func opsOutCluster(r *opsReport, id string) string {
	for _, c := range r.Clusters {
		if c.ID == id {
			return c.Label
		}
	}
	return ""
}

// opsOutName is what a note and a report are about: the cluster that is picked, or the capture.
func opsOutName(r *opsReport) string {
	if s := opsOutCluster(r, r.Cluster); s != "" {
		return s
	}
	if len(r.Clusters) == 1 {
		return r.Clusters[0].Label
	}
	return firstNonEmpty(r.Name, "a cluster")
}

// source says which capture it is, and how much of it there is.
func (d *opsOutDoc) source(r *opsReport) {
	d.para(opsBold(r.Account.Headline))
	s := "Capture of " + firstNonEmpty(opsOutTime(r.CapturedAt), "an unknown time")
	if r.Name != "" && r.Name != opsOutName(r) {
		s += " (" + r.Name + ")"
	}
	for _, x := range []string{r.Coverage.Collector, r.Coverage.Line} {
		if x != "" {
			s += ". " + strings.TrimSuffix(x, ".")
		}
	}
	d.para(opsDim(opsOutSentence(s)))
}

func (d *opsOutDoc) account(r *opsReport) {
	d.para(opsT(r.Account.Plain))
	d.para(opsT(r.Account.Aside))
	d.para(opsDim(r.Account.Read))
}

// ask writes what is asked for, as numbered lines with their commands.
func (d *opsOutDoc) asks(l []opsAsk) {
	for i, a := range l {
		runs := []opsOutRun{opsBold(opsOutSentence(a.What))}
		if a.Cost != "" {
			runs = append(runs, opsT(" It tells: "+opsOutAfter(a.Cost)))
		}
		if a.Get != "" {
			runs = append(runs, opsT(" "+opsOutSentence(a.Get)))
		}
		d.item(fmt.Sprintf("%d.", i+1), runs...)
		d.code("sh", a.Cmd)
	}
}

const opsNoteCites = 3 // sources named after a step

// problem writes one problem. whole: with every claim and its excerpt, as in the report.
func (d *opsOutDoc) problem(r *opsReport, p *opsProblem, head string, level int, whole bool) {
	d.head(level, head+p.Title)
	runs := []opsOutRun{opsBold(opsOutSeverity(p.Severity)), opsT(", " + opsOutSince(p, r.CapturedAt) + ".")}
	if p.Rank != "" {
		runs = append(runs, opsT(" "+opsOutSentence(p.Rank)))
	}
	if len(r.Clusters) > 1 && r.Cluster == "all" {
		if s := opsOutCluster(r, p.Cluster); s != "" {
			runs = append(runs, opsT(" Cluster "+s+"."))
		}
	}
	d.para(runs...)
	d.para(opsT(opsOutSentence(p.Detail)))
	if p.Aside != nil {
		d.para(opsT("Set aside by " + p.Aside.By + ": " + opsOutStop(p.Aside.Reason)))
	}
	if len(p.Steps) > 0 {
		d.para(opsBold("From cause to consequence"))
	}
	for i, s := range p.Steps {
		role := map[string]string{opsCause: "Cause: ", opsConsequence: "Then: ", opsRisk: "What comes next: "}[s.Role]
		runs := []opsOutRun{opsBold(role), opsT(opsOutStop(s.Title))}
		if s.Detail != "" {
			runs = append(runs, opsT(" "+opsOutSentence(s.Detail)))
		}
		runs = append(runs, opsDim(" ("+opsOutTrust(s)))
		if !whole {
			seen := map[string]bool{}
			for _, ct := range s.Evidence {
				if at := opsOutPlace(ct); at != "" && !seen[at] && len(seen) < opsNoteCites {
					seen[at] = true
					runs = append(runs, opsDim(", "), opsCode(at))
				}
			}
		}
		d.item(fmt.Sprintf("%d.", i+1), append(runs, opsDim(")"))...)
		if whole {
			d.evidence(s.Evidence)
		}
	}
	if len(p.Next) > 0 {
		d.para(opsBold("What to do"))
		for i, n := range p.Next {
			runs := []opsOutRun{opsT(opsOutStop(n.Title))}
			if n.Text != "" {
				runs = append(runs, opsT(" "+opsOutSentence(n.Text)))
			}
			if n.Doc != "" {
				runs = append(runs, opsT(" See "), opsT(n.Doc))
			}
			d.item(fmt.Sprintf("%d.", i+1), runs...)
			d.code("sh", n.Cmd)
		}
	}
	if len(p.Alts) > 0 {
		d.para(opsBold("What else would look like this"))
		for _, a := range p.Alts {
			d.item("-", opsT(opsOutSentence(a.What)), opsT(" "+opsOutSentence(a.Why)))
			d.code("sh", a.Cmd)
		}
	}
	if len(p.Ask) > 0 && whole {
		d.para(opsBold("What would settle it"))
		d.asks(p.Ask)
	}
	for _, k := range p.Known {
		s := "Matches the signature of a known issue, which is not a diagnosis: " + k.Key + ", " + opsOutStop(k.Title)
		if k.Fixed != "" {
			s += " Fixed in " + k.Fixed + "."
		}
		if k.Checked != "" {
			s += " Checked " + k.Checked + "."
		}
		d.para(opsT(s), opsT(opsOutIf(k.URL != "", " "+k.URL)))
	}
	if len(p.SeenIn) > 0 {
		var l []string
		for i, s := range p.SeenIn {
			if i == 5 {
				l = append(l, fmt.Sprintf("and %d more", len(p.SeenIn)-i))
				break
			}
			l = append(l, s.Name+" ("+firstNonEmpty(opsOutTime(opsMS(s.At)), s.At)+")")
		}
		d.para(opsT("Seen before in: " + strings.Join(l, ", ") + "."))
	}
}

func (d *opsOutDoc) evidence(l []opsCite) {
	for _, ct := range l {
		runs := []opsOutRun{opsT(opsOutSentence(ct.Claim))}
		if at := opsOutPlace(ct); at != "" {
			runs = append(runs, opsT(" "), opsCode(at))
		}
		d.item("-", runs...)
		if len(ct.Excerpt) > 0 {
			d.add(opsOutBlock{Kind: opsOutBlockCode, Lines: ct.Excerpt})
		}
	}
}

const opsNoteLoose = 12

// opsNoteOf is the note of a capture, or of one problem of it.
func opsNoteOf(r *opsReport, asks []opsAsk, only *opsProblem) *opsOutDoc {
	d := &opsOutDoc{Title: opsOutName(r)}
	if only != nil {
		d.problem(r, only, "", 2, false)
		if len(only.Ask) > 0 {
			d.para(opsBold("What to ask for"))
			d.asks(only.Ask)
		}
		d.source(r)
		return d
	}
	d.head(2, "What the capture of "+opsOutName(r)+" says")
	d.source(r)
	d.account(r)
	on, aside := opsOutSplit(r.Problems)
	for i, p := range on {
		d.problem(r, p, fmt.Sprintf("%d. ", i+1), 3, false)
	}
	loose := opsOutLoose(r)
	for i, f := range loose {
		if f.Severity == "note" { // sorted: the rest are notes too
			loose = loose[:i]
			break
		}
	}
	if len(loose) > 0 {
		d.head(3, "Also found")
		for i, f := range loose {
			if i == opsNoteLoose {
				d.item("-", opsT(fmt.Sprintf("And %d more.", len(loose)-i)))
				break
			}
			d.item("-", opsBold(opsOutSeverity(f.Severity)+": "), opsT(opsOutStop(f.Title)))
		}
	}
	if len(aside) > 0 {
		d.head(3, "Set aside")
		for _, p := range aside {
			d.item("-", opsT(opsOutStop(p.Title)), opsT(" "+p.Aside.By+": "+opsOutStop(p.Aside.Reason)))
		}
	}
	if len(asks) > 0 {
		d.head(3, "To ask for")
		d.para(opsT("These commands only read."))
		d.asks(asks)
	}
	return d
}

// opsNoteFor puts the note together for a capture that is open. id "" is the whole of it; ok is false when
// it has no such problem.
func (a *App) opsNoteFor(c *opsCase, pick, id string) (d *opsOutDoc, ok bool) {
	r := a.opsReport(c, pick)
	if id == "" {
		return opsNoteOf(r, opsAsksFor(c, r.Problems, pick), nil), true
	}
	p := a.opsProblemByID(c, id)
	if p == nil {
		return nil, false
	}
	if a != nil {
		a.opsSeenIn(c, []*opsProblem{p})
	}
	opsKnownIn(c, []*opsProblem{p})
	return opsNoteOf(r, nil, p), true
}

func (a *App) handleOpsNote(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	d, ok := a.opsNoteFor(c, c.opsPick(r), r.URL.Query().Get("problem"))
	if !ok {
		writeErr(w, http.StatusNotFound, "that problem is not in this capture")
		return
	}
	d.Now = time.Now()
	writeJSON(w, http.StatusOK, map[string]string{"text": d.Markdown()})
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/note", Group: gOpSum, Handler: m((*App).handleOpsNote),
		Summary: "A capture as a note for a case, in Markdown: the account, the problems from cause to consequence, what to do and what to ask for, with names only. ?src=, ?cluster=, or ?problem= for one problem. Answers {\"text\"}."})
}
