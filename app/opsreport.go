package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// opsreport.go: a capture as a file for a case: what the note says (opsnote.go), with the lines it was read
// from, the checks, the database's own view, backups, certificates, the settings that were judged and the
// timeline as a table; and the comparison of two captures. Markdown and PDF are one document in two forms
// (opsdoc.go); JSON is the problem model itself.

const opsReportFormat = "dbcanvas-opsummary-report-1"

// opsReportFile is the JSON form.
type opsReportFile struct {
	Format       string         `json:"format"`
	WrittenAt    string         `json:"writtenAt,omitempty"`
	Report       *opsReport     `json:"report"`
	Databases    []*opsDBView   `json:"databases"`
	Backups      *opsBackupView `json:"backups"`
	Certificates []opsCertRow   `json:"certificates"`
	Settings     []opsLint      `json:"settings"`
	Asks         []opsAsk       `json:"asks"`
	Timeline     []opsMoment    `json:"timeline"`
	TimelineLeft int            `json:"timelineLeft,omitempty"` // moments left out
	Messages     []opsMsgGroup  `json:"messages"`               // the operators' own, grouped
	Comparison   *opsComparison `json:"comparison,omitempty"`   // instead of all of the above
}

const (
	opsReportMoments = 120  // rows of the timeline in Markdown and PDF
	opsJSONMoments   = 5000 // and in JSON
	opsReportRows    = 40   // of any other table
)

// opsOutMoments picks at most n moments of a cluster, in their order: what failed or changed goes before
// what did not, and the later before the earlier.
func opsOutMoments(c *opsCase, pick string, n int) (out []opsMoment, left int) {
	for _, x := range c.Moments() {
		if x.At > 0 && (x.Obj == nil || opsIn(c.ClusterOf(x.Obj), pick)) {
			out = append(out, x)
		}
	}
	if left = len(out) - n; left > 0 {
		rank := map[string]int{"bad": 0, "warn": 1, "change": 2, "good": 3}
		of := func(x opsMoment) int {
			if x.Prob != "" {
				return -1
			}
			if r, ok := rank[x.Tone]; ok {
				return r
			}
			return 4
		}
		sort.SliceStable(out, func(i, j int) bool {
			if a, b := of(out[i]), of(out[j]); a != b {
				return a < b
			}
			return out[i].At > out[j].At
		})
		out = out[:n]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return opsSome(out), max(0, left)
}

func (a *App) opsReportFileOf(c *opsCase, pick string, moments int) *opsReportFile {
	f := &opsReportFile{Format: opsReportFormat, Report: a.opsReport(c, pick), Databases: []*opsDBView{}, Backups: &opsBackupView{}, Certificates: []opsCertRow{},
		Settings: opsPicked(c.Lints(), pick, func(l opsLint) string { return l.Cluster }), Messages: []opsMsgGroup{}}
	for _, v := range c.DB() {
		if opsIn(v.Cluster, pick) {
			f.Databases = append(f.Databases, v)
		}
	}
	if b := c.Backups(); b != nil {
		v := *b
		v.Newest = opsPicked(b.Newest, pick, func(x opsRestorePoint) string { return x.Cluster })
		v.Runs = opsPicked(b.Runs, pick, func(x opsBackupRun) string { return x.Cluster })
		f.Backups = &v
	}
	if s := c.Security(); s != nil {
		f.Certificates = opsPicked(s.Certs, pick, func(x opsCertRow) string { return x.Cluster })
	}
	if v := c.OperatorView(); v != nil {
		for _, o := range v.Operators {
			f.Messages = append(f.Messages, opsPicked(o.Groups, pick, func(g opsMsgGroup) string { return g.Cluster })...)
		}
	}
	f.Asks = opsSome(opsAsksFor(c, f.Report.Problems, pick))
	f.Timeline, f.TimelineLeft = opsOutMoments(c, pick, moments)
	return f
}

// cut keeps a table short, and says what it left out.
func (d *opsOutDoc) tableCut(head []string, rows [][]string, most int, where string) {
	n := len(rows)
	if n > most {
		rows = rows[:most]
	}
	d.table(head, rows)
	if n > most {
		d.para(opsDim(fmt.Sprintf("%d more are left out here: %s.", n-most, where)))
	}
}

var opsOutTones = map[string]string{"good": "Good", "warn": "Take note", "bad": "Failing", "change": "Changed", "none": "Not in the capture", "done": "Finished"}

// doc is the report as a document.
func (f *opsReportFile) doc() *opsOutDoc {
	if f.Comparison != nil {
		return opsCompareDoc(f.Comparison)
	}
	r := f.Report
	d := &opsOutDoc{Title: "Operator Summary: " + opsOutName(r)}
	d.head(1, d.Title)
	d.source(r)
	d.account(r)
	var rows [][]string
	for _, t := range r.Tiles {
		rows = append(rows, []string{t.Label, firstNonEmpty(opsOutTones[t.Tone], t.Tone), t.Value, t.Hint})
	}
	d.table([]string{"Check", "State", "What it is", "More"}, rows)

	on, aside := opsOutSplit(r.Problems)
	d.head(2, "Problems")
	if len(on) == 0 {
		d.para(opsT("None."))
	}
	for i, p := range on {
		d.problem(r, p, fmt.Sprintf("%d. ", i+1), 3, true)
	}
	if len(aside) > 0 {
		d.head(2, "Set aside")
		for _, p := range aside {
			d.problem(r, p, "", 3, true)
		}
	}
	if loose := opsOutLoose(r); len(loose) > 0 {
		d.head(2, "Findings no problem explains")
		for _, x := range loose {
			d.item("-", opsBold(opsOutSeverity(x.Severity)+": "), opsT(opsOutStop(x.Title)), opsT(opsOutIf(x.Severity != "note", " "+opsOutSentence(x.Detail))))
			for i, ct := range x.Evidence {
				if at := opsOutPlace(ct); i == 0 && at != "" { // in the item above
					b := &d.Blocks[len(d.Blocks)-1]
					b.Runs = append(b.Runs, opsT(" "), opsCode(at))
				}
			}
		}
	}
	if len(r.Folds) > 0 {
		d.head(2, "In one line each")
		for _, x := range r.Folds {
			d.item("-", opsBold(x.Label+": "), opsT(opsOutSentence(x.Text)))
		}
	}
	for _, v := range f.Databases {
		d.database(v, opsOutCluster(r, v.Cluster), len(f.Databases) > 1)
	}
	d.backups(f.Backups)
	rows = nil
	for _, x := range f.Certificates {
		left := fmt.Sprintf("%d days left", x.Days)
		if x.Days < 0 {
			left = strings.TrimSuffix(opsLeftText(x.Days), " the capture")
		}
		rows = append(rows, []string{x.NS + "/" + x.Secret, x.Entry, opsOutTime(x.NotAfter), left, x.Renewal})
	}
	if len(rows) > 0 {
		d.head(2, "Certificates")
		d.tableCut([]string{"Secret", "Entry", "Ends", "At the capture", "Renewal"}, rows, opsReportRows, "the JSON form has them")
	}
	rows = nil
	for _, x := range f.Settings {
		at := x.Field
		if x.Value != "" {
			at += ": " + x.Value
		}
		rows = append(rows, []string{x.Title, at, x.Better, x.Detail})
	}
	if len(rows) > 0 {
		d.head(2, "Settings to look at")
		d.tableCut([]string{"What", "Now", "Better", "Why"}, rows, opsReportRows, "the JSON form has them")
	}
	rows = nil
	for _, g := range f.Messages {
		if g.Level == "info" || g.Level == "debug" {
			continue
		}
		rows = append(rows, []string{g.Level, fmt.Sprint(g.Count), opsOutTime(g.First), opsOutTime(g.Last), opsOutObj(g.Obj), g.Message})
	}
	if len(rows) > 0 {
		d.head(2, "What the operator logged")
		d.tableCut([]string{"Level", "Times", "First", "Last", "About", "Message"}, rows, opsReportRows, "the JSON form has them")
	}
	d.timeline(f.Timeline, f.TimelineLeft)
	if len(r.Missing)+len(r.Coverage.Errors) > 0 {
		d.head(2, "What this capture cannot tell")
		for _, x := range append(append([]opsAsk{}, r.Missing...), r.Coverage.Errors...) {
			d.item("-", opsBold(opsOutSentence(x.What)), opsT(" "+opsOutSentence(x.Why)), opsT(" "+opsOutCost(x.Cost)))
		}
	}
	if len(f.Asks) > 0 {
		d.head(2, "To ask for")
		d.para(opsT("These commands only read."))
		d.asks(f.Asks)
	}
	return d
}

func opsOutCost(s string) string {
	if s == "" {
		return ""
	}
	return "What it costs: " + opsOutAfter(s)
}

func (d *opsOutDoc) database(v *opsDBView, label string, many bool) {
	if len(v.Members)+len(v.Facts)+len(v.Joins) == 0 && v.Lead == "" {
		return
	}
	t := "The database's own view"
	if many && label != "" {
		t += ": " + label
	}
	d.head(2, t)
	d.para(opsT(v.Lead))
	var rows [][]string
	for _, m := range v.Members {
		more := []string{}
		for _, c := range m.Cells {
			if c.Value != "" {
				more = append(more, c.Label+" "+c.Value)
			}
		}
		rows = append(rows, []string{m.Name, m.Role, m.State, m.Pod, firstNonEmpty(m.Lag, m.Pos), strings.Join(more, ", "), m.How})
	}
	d.table([]string{"Member", "Role", "State", "Kubernetes says", "Position or lag", "More", "Read from"}, rows)
	for _, x := range v.Facts {
		d.item("-", opsBold(x.Label+": "), opsT(x.Value), opsT(opsOutIf(x.Hint != "", " ("+x.Hint+")")))
	}
	rows = nil
	for _, j := range v.Joins {
		rows = append(rows, []string{opsOutObj(j.Obj), j.K8s, j.DB, j.Reading})
	}
	d.table([]string{"Object", "Kubernetes says", "The database says", "Together"}, rows)
	if rec := v.Recover; rec != nil && rec.Needed {
		d.para(opsBold("To start it again: "), opsT(rec.Why))
		for i, n := range rec.Steps {
			d.item(fmt.Sprintf("%d.", i+1), opsT(opsOutStop(n.Title)), opsT(" "+opsOutSentence(n.Text)))
			d.code("sh", n.Cmd)
		}
	}
	d.para(opsDim(v.Note))
}

func opsOutIf(on bool, s string) string {
	if on {
		return s
	}
	return ""
}

func (d *opsOutDoc) backups(v *opsBackupView) {
	if v == nil || len(v.Newest)+len(v.Runs) == 0 {
		return
	}
	d.head(2, "Backups")
	for _, p := range v.Newest {
		d.para(opsT(p.Text))
	}
	runs := append([]opsBackupRun{}, v.Runs...)
	sort.SliceStable(runs, func(i, j int) bool { return max(runs[i].Start, runs[i].End) > max(runs[j].Start, runs[j].End) })
	var rows [][]string
	for _, x := range runs {
		name := x.Obj.Name
		if x.Restore {
			name += " (restore)"
		}
		rows = append(rows, []string{name, x.Schedule, k8sUpper(x.State), opsOutTime(x.Start), opsOutTime(x.End), x.Storage, x.Reason})
	}
	d.tableCut([]string{"Run", "Schedule", "State", "Began", "Ended", "Storage", "Why it failed"}, rows, opsReportRows, "the newest are listed")
}

func (d *opsOutDoc) timeline(l []opsMoment, left int) {
	if len(l) == 0 {
		return
	}
	d.head(2, "Timeline")
	if left > 0 {
		d.para(opsT(fmt.Sprintf("%d moments are left out: what failed or changed is kept first, then the latest.", left)))
	}
	rows := make([][]string, 0, len(l))
	for _, m := range l {
		at := time.UnixMilli(m.At).UTC().Format("2006-01-02 15:04:05")
		if m.End > m.At {
			at += " to " + time.UnixMilli(m.End).UTC().Format("15:04:05")
		}
		text := m.Text
		if m.Count > 1 {
			text += fmt.Sprintf(" (%d times)", m.Count)
		}
		if m.Trust == opsInferred {
			text += " (inferred)"
		}
		place := ""
		if m.Cite != nil {
			place = opsOutPlace(*m.Cite)
		}
		rows = append(rows, []string{at, firstNonEmpty(opsOutObj(m.Obj), m.Lane), firstNonEmpty(opsOutTones[m.Tone], m.Tone), text, place})
	}
	d.table([]string{"UTC", "Object", "State", "What happened", "Read from"}, rows)
}

// ---------------------------------------------------------------- a comparison

func opsOutSide(s opsCompareSide) string {
	return firstNonEmpty(s.Note, s.Name, s.Src) + ", " + firstNonEmpty(opsOutTime(s.At), "at an unknown time")
}

// opsOutFirstSay is the sentence about the earliest change, where rows are marked with a word and not lit.
func opsOutFirstSay(x *opsComparison) string {
	return strings.NewReplacer("The highlighted row is", "The row marked first is", "The highlighted rows are", "The rows marked first are").Replace(x.FirstSay)
}

func opsCompareDoc(x *opsComparison) *opsOutDoc {
	d := &opsOutDoc{Title: "Operator Summary: two captures compared"}
	d.head(1, d.Title)
	d.item("-", opsBold("Before: "), opsT(opsOutSide(x.A)))
	d.item("-", opsBold("After: "), opsT(opsOutSide(x.B)))
	d.para(opsDim(opsOutSentence(x.Line)))
	d.para(opsT(x.Plain))
	for _, g := range []struct {
		head, none string
		l          []opsCompareProblem
	}{{"New problems", "None.", x.New}, {"Still there", "None.", x.Still}, {"Gone", "None.", x.Gone}} {
		d.head(2, g.head)
		if len(g.l) == 0 {
			d.para(opsT(g.none))
		}
		for _, p := range g.l {
			runs := []opsOutRun{opsBold(opsOutSeverity(p.Severity) + ": "), opsT(opsOutStop(p.Title))}
			if p.Detail != "" {
				runs = append(runs, opsT(" "+opsOutSentence(p.Detail)))
			}
			if p.Was != "" {
				runs = append(runs, opsT(" It was "+strings.ToLower(opsOutSeverity(p.Was))+" before."))
			}
			if p.Unsure {
				runs = append(runs, opsT(" The later capture does not hold what would show it, so this is not certain."))
			}
			if p.Aside {
				runs = append(runs, opsT(" Set aside."))
			}
			d.item("-", runs...)
		}
	}
	d.head(2, "What changed")
	if len(x.Rows) == 0 {
		d.para(opsT("Nothing that matters."))
	}
	var rows [][]string
	for _, r := range x.Rows {
		at := opsOutTime(r.At)
		if at != "" && r.By {
			at = "by " + at
		}
		if r.First {
			at = strings.TrimSpace("First. " + at)
		}
		field := r.Field
		if r.In != "" {
			field += " in " + r.In
		}
		rows = append(rows, []string{opsOutObj(&r.Obj), field, firstNonEmpty(r.A, "not there"), firstNonEmpty(r.B, "not there"), at})
	}
	d.table([]string{"Object", "What", "Before", "After", "When"}, rows)
	d.para(opsT(opsOutFirstSay(x)))
	if x.Left > 0 {
		d.para(opsDim(fmt.Sprintf("%d more differences are left out.", x.Left)))
	}
	if len(x.Images)+len(x.ImagesSay) > 0 {
		d.head(2, "Images")
		d.para(opsT(x.ImagesSay))
		rows = nil
		for _, i := range x.Images {
			b := firstNonEmpty(i.B, "not there")
			if i.Digest {
				b += " (the same tag, another image behind it)"
			}
			rows = append(rows, []string{opsOutObj(&i.Obj), i.Container, firstNonEmpty(i.A, "not there"), b})
		}
		d.table([]string{"Object", "Container", "Before", "After"}, rows)
	}
	if len(x.Config) > 0 {
		d.head(2, "Configuration")
		for _, c := range x.Config {
			d.para(opsBold(c.Title))
			var b strings.Builder
			for _, l := range c.Lines {
				if l.Op == "fold" {
					fmt.Fprintf(&b, "@@ %d lines are the same @@\n", l.N)
					continue
				}
				b.WriteString(orDefault(l.Op, " ") + " " + strings.TrimRight(l.Text, "\n") + "\n")
			}
			d.code("diff", b.String())
			if c.Cut {
				d.para(opsDim("Only the beginning of this difference is shown."))
			}
		}
	}
	if len(x.Messages)+len(x.MsgSay) > 0 {
		d.head(2, "The operator's messages")
		d.para(opsT(x.MsgSay))
		rows = nil
		for _, m := range x.Messages {
			rows = append(rows, []string{map[string]string{"new": "New", "gone": "Gone", "rate": "Rate changed"}[m.State], m.Level, fmt.Sprint(m.A), fmt.Sprint(m.B), m.Message})
		}
		d.tableCut([]string{"", "Level", "Before", "After", "Message"}, rows, opsReportRows, "the JSON form has them")
	}
	if len(x.Notes) > 0 {
		d.head(2, "What the two captures cannot tell")
		for _, n := range x.Notes {
			d.item("-", opsT(opsOutSentence(n)))
		}
	}
	return d
}

// ---------------------------------------------------------------- the forms

var opsReportTypes = map[string]string{"md": "text/markdown; charset=utf-8", "pdf": "application/pdf", "json": "application/json"}

// opsIndented is v as JSON to read, masked.
func opsIndented(v any) ([]byte, error) {
	raw, err := opsOutJSON(v)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return nil, err
	}
	return append(b.Bytes(), '\n'), nil
}

// render writes the report in one of its forms.
func (f *opsReportFile) render(format string, now time.Time) ([]byte, error) {
	switch format {
	case "md", "pdf":
		d := f.doc()
		d.Now = now
		if format == "pdf" {
			return d.PDF(), nil
		}
		return []byte(d.Markdown()), nil
	case "json":
		if !now.IsZero() {
			f.WrittenAt = now.UTC().Format(time.RFC3339)
		}
		if f.Comparison != nil {
			return opsIndented(struct {
				Format     string         `json:"format"`
				WrittenAt  string         `json:"writtenAt,omitempty"`
				Comparison *opsComparison `json:"comparison"`
			}{f.Format, f.WrittenAt, f.Comparison})
		}
		return opsIndented(f)
	}
	return nil, fmt.Errorf("format is md, pdf or json, not %q", format)
}

// name is the file's, without its ending.
func (f *opsReportFile) name() string {
	s, at := "", int64(0)
	if x := f.Comparison; x != nil {
		s, at = "compare "+firstNonEmpty(x.B.Name, x.B.Src), x.B.At
	} else {
		s, at = opsOutName(f.Report), f.Report.CapturedAt
	}
	if at > 0 {
		s += " " + time.UnixMilli(at).UTC().Format("2006-01-02 1504")
	}
	return "operator-summary-" + orDefault(caseSlug(s), "capture")
}

func (f *opsReportFile) moments(format string) int {
	if format == "json" {
		return opsJSONMoments
	}
	return opsReportMoments
}

// opsTwoCases orders two captures by their time: the earlier one is "before".
func opsTwoCases(x, y *opsCase) (*opsCase, *opsCase) {
	if x.At.After(y.At) {
		return y, x
	}
	return x, y
}

func (a *App) handleOpsReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	format := orDefault(q.Get("format"), "md")
	if opsReportTypes[format] == "" {
		writeErr(w, http.StatusBadRequest, "format is md, pdf or json")
		return
	}
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	f := &opsReportFile{Format: opsReportFormat}
	if with := q.Get("with"); with != "" {
		o, ok := a.opsForSrc(w, r, with)
		if !ok {
			return
		}
		if o.Src == c.Src {
			writeErr(w, http.StatusBadRequest, "Both are the same capture. Pick another one to compare it with.")
			return
		}
		x, y := opsTwoCases(c, o)
		f.Comparison = opsCompare(x, y, q.Get("cluster"), a.opsProblemsFor(x, "all"), a.opsProblemsFor(y, "all"))
	} else {
		f = a.opsReportFileOf(c, c.opsPick(r), f.moments(format))
	}
	b, err := f.render(format, time.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	how := "attachment"
	if q.Get("inline") != "" {
		how = "inline"
	}
	w.Header().Set("Content-Type", opsReportTypes[format])
	w.Header().Set("Content-Disposition", how+`; filename="`+f.name()+"."+format+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(b)
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/report", Group: gOpSum, Media: mediaDownload, Handler: m((*App).handleOpsReport),
		Summary: "A capture as a file for a case: ?src=, ?cluster=, ?format=md (default), pdf or json. The note with its excerpts, the checks, the database, backups, certificates and the timeline as a table. ?with=dump:<id> writes the comparison of the two instead; ?inline=1 shows it in the browser."})
}
