package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// opsevidence.go: a capture, a problem of it or a moment of its timeline as evidence in an investigation
// (cases.go), on the investigation's clock beside logs and packets. The item holds the reading itself, so
// it outlives the capture and travels with an exported investigation; the capture is kept for good all the
// same, so that the item's link goes on opening it.

const opsEvidenceFormat = "dbcanvas-opsummary-1"

type opsEvidence struct {
	Format   string        `json:"format"`
	Type     string        `json:"type"` // capture | problem | moment
	Src      string        `json:"src"`
	Capture  string        `json:"capture"` // its name
	Cluster  string        `json:"cluster,omitempty"`
	Headline string        `json:"headline,omitempty"` // operator, database and Kubernetes with their versions
	Taken    int64         `json:"taken"`              // when the capture was, ms UTC
	From     int64         `json:"from"`
	To       int64         `json:"to"`
	At       int64         `json:"at,omitempty"` // a moment
	Note     string        `json:"note,omitempty"`
	Account  string        `json:"account,omitempty"`
	Problems []*opsProblem `json:"problems"`
	Moments  []opsMoment   `json:"moments"`
	Left     int           `json:"momentsLeftOut,omitempty"`
	Report   string        `json:"report,omitempty"` // Markdown
}

const (
	opsEvidenceMoments = 400
	opsMomentAround    = 30 * 1000 // ms on both sides of a moment, as the timeline shows it
)

// opsPageLink is the page's address of a capture, a problem or a moment, written as the page writes its own
// (web/src/lib/opsLink.js).
func opsPageLink(src, cluster, problem string, at int64) string {
	enc := func(s string) string {
		return strings.NewReplacer("+", "%20", "%2F", "/", "%3A", ":", "%40", "@").Replace(url.QueryEscape(s))
	}
	href := "#diagnose/k8s-dump?src=" + enc(src)
	if cluster != "" && cluster != "all" {
		href += "&cluster=" + enc(cluster)
	}
	switch {
	case problem != "":
		href += "&problem=" + enc(problem)
	case at > 0:
		href += fmt.Sprintf("&tab=timeline&at=%d", at)
	}
	return href
}

// opsEvidenceOf reads what is sent: the problem with this id, the moment at, or with neither the whole
// capture.
func (a *App) opsEvidenceOf(c *opsCase, pick, id string, at int64) (*opsEvidence, error) {
	r := a.opsReport(c, pick)
	taken := c.At.UnixMilli()
	ev := &opsEvidence{Format: opsEvidenceFormat, Type: "capture", Src: c.Src, Capture: r.Name, Cluster: opsOutName(r), Headline: r.Account.Headline, Taken: taken, From: taken, To: taken,
		Problems: []*opsProblem{}, Moments: []opsMoment{}}
	switch {
	case id != "":
		p := a.opsProblemByID(c, id)
		if p == nil {
			return nil, errors.New("that problem is not in this capture")
		}
		ev.Type, ev.Problems = "problem", []*opsProblem{p}
		if s := opsOutCluster(r, p.Cluster); s != "" {
			ev.Cluster = s
		}
		for _, m := range c.Moments() {
			if m.Prob == p.ID && m.At > 0 {
				ev.Moments = append(ev.Moments, m)
			}
		}
		ev.Report = opsNoteOf(r, nil, p).Markdown()
	case at > 0:
		ev.Type, ev.At, ev.From, ev.To = "moment", at, at-opsMomentAround, at+opsMomentAround
		for _, m := range c.Moments() {
			if m.At <= ev.To && max(m.At, m.End) >= ev.From && (m.Obj == nil || opsIn(c.ClusterOf(m.Obj), pick)) {
				if m.At < ev.From { // it had begun long before, and is still going on
					continue
				}
				ev.Moments = append(ev.Moments, m)
			}
		}
		if len(ev.Moments) == 0 {
			return nil, errors.New("the capture has no record within 30 seconds of that moment")
		}
	default:
		ev.Account = r.Account.Plain
		on, _ := opsOutSplit(r.Problems)
		ev.Problems = append(ev.Problems, on...)
		ev.Moments, ev.Left = opsOutMoments(c, pick, opsEvidenceMoments)
		ev.Report = opsNoteOf(r, opsAsksFor(c, r.Problems, pick), nil).Markdown()
	}
	if len(ev.Moments) > opsEvidenceMoments {
		ev.Left = len(ev.Moments) - opsEvidenceMoments
		ev.Moments = ev.Moments[ev.Left:]
	}
	if ev.Type != "moment" {
		// It lasts from the first thing that is known of it to the capture.
		early := func(ms int64) {
			if ms > 0 && ms < ev.From {
				ev.From = ms
			}
		}
		for _, p := range ev.Problems {
			early(p.Since)
			for _, s := range p.Steps {
				early(s.At)
			}
		}
	}
	return ev, nil
}

func opsEvidenceUpload(ev *opsEvidence, cluster string) (caseUpload, error) {
	f := &caseFacts{OwnFrom: ev.From / 1000, OwnTo: (ev.To + 999) / 1000, Zone: "Z", ZoneOK: true, ZoneHow: "the capture's times are UTC", Lines: len(ev.Moments)}
	clock := func(ms int64) string { return time.UnixMilli(ms).UTC().Format("15:04:05") }
	what, id := "", ""
	switch ev.Type {
	case "problem":
		p := ev.Problems[0]
		id, what = p.ID, p.Title
		f.Summary = opsOutStop(p.Title) + " " + opsOutSentence(p.Detail)
		for _, s := range p.Steps {
			f.Notes = append(f.Notes, k8sUpper(s.Role)+": "+s.Title+" ("+opsOutTrust(s)+")")
		}
	case "moment":
		what = "the timeline at " + clock(ev.At)
		f.Summary = k8sTally(len(ev.Moments), "record", "records") + " within 30 s of " + clock(ev.At) + " UTC"
		for _, m := range ev.Moments {
			f.Notes = append(f.Notes, clock(m.At)+" "+m.Text)
		}
	default:
		what = "capture of " + opsOutTime(ev.Taken)
		f.Summary = ev.Account
		for _, p := range ev.Problems {
			f.Notes = append(f.Notes, opsOutSeverity(p.Severity)+": "+p.Title)
		}
	}
	if n := len(f.Notes); n > 12 {
		f.Notes = append(f.Notes[:12], fmt.Sprintf("and %d more", n-12))
	}
	if ev.Note != "" {
		f.Notes = append([]string{ev.Note}, f.Notes...)
	}
	f.Summary = k8sCutText(opsOutText(strings.TrimSpace(f.Summary)), 600)
	for i := range f.Notes {
		f.Notes[i] = k8sCutText(opsOutText(f.Notes[i]), 300)
	}
	data, err := opsIndented(ev)
	return caseUpload{Name: k8sCutText(orDefault(caseSlug(ev.Cluster+" "+what), "capture"), 90) + ".operator-summary.json", Data: data, Medium: medOpSummary, Facts: f,
		Link: &caseLink{Kind: "opsummary", Href: opsPageLink(ev.Src, cluster, id, ev.At), Label: opsOutText(ev.Cluster + ", " + what)}}, err
}

type opsCaseReq struct {
	Src     string `json:"src"`
	Cluster string `json:"cluster"`
	Problem string `json:"problem"` // one problem's id
	At      int64  `json:"at"`      // or a moment of the timeline, ms
	CaseID  int64  `json:"caseId"`  // 0: a new investigation
	Title   string `json:"title"`   // of a new one
	Note    string `json:"note"`
}

func (a *App) handleOpsCase(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req opsCaseReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	c, ok := a.opsForSrc(w, r, req.Src)
	if !ok {
		return
	}
	out, code, err := a.opsSendCase(u, c, req)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *App) opsSendCase(u User, c *opsCase, req opsCaseReq) (*opdCaseSent, int, error) {
	pick := "all"
	if c.Cluster(req.Cluster) != nil {
		pick = req.Cluster
	} else if req.Cluster == "" && len(c.clusters) == 1 {
		pick = c.clusters[0].ID
	}
	if req.Problem != "" && req.At > 0 {
		return nil, http.StatusBadRequest, errors.New("name a problem or a moment, not both")
	}
	title := ""
	if req.CaseID != 0 {
		k, err := a.store.CaseGet(u.ID, req.CaseID)
		if err != nil {
			return nil, http.StatusNotFound, errors.New("no such investigation")
		}
		title = k.Title
	}
	ev, err := a.opsEvidenceOf(c, pick, req.Problem, req.At)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	ev.Note = k8sCutText(strings.TrimSpace(req.Note), k8sMarkMax)
	up, err := opsEvidenceUpload(ev, pick)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if c.Dump != nil {
		keep := true
		if err := a.store.opsSetAbout(c.Dump.ID, opsDumpAbout{Keep: &keep}); err != nil {
			return nil, http.StatusInternalServerError, fmt.Errorf("the capture could not be kept: %w", err)
		}
	}
	cid := req.CaseID
	if cid == 0 {
		if title = strings.TrimSpace(req.Title); title == "" {
			title = ev.Cluster
			if len(ev.Problems) > 0 && ev.Type == "problem" {
				title += ": " + ev.Problems[0].Title
			}
		}
		title = k8sCutText(opsOutText(title), caseMaxTitle)
		if cid, err = a.store.CaseCreate(u.ID, caseRecord{Title: title, Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}}); err != nil {
			return nil, http.StatusInternalServerError, err
		}
	}
	added, skipped, err := a.caseAdd(u, cid, []caseUpload{up}, "", []string{"operator-summary"})
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	return &opdCaseSent{CaseID: cid, Title: title, Added: coreNonNil(added), Skipped: coreNonNil(skipped), Links: []string{up.Link.Href}}, 0, nil
}

// caseReadOpSummary gives an investigation what a capture says, on its clock: each problem as a finding
// from when it began, the steps that have a time and the records of the timeline as events.
func caseReadOpSummary(c *caseRecord, it caseItem) []caseReading {
	var ev opsEvidence
	if json.Unmarshal(caseItemBytes(c.ID, it), &ev) != nil || ev.Format != opsEvidenceFormat {
		return nil
	}
	off := it.Clock.Offset
	var out []caseReading
	add := func(id, kind, level, topic, title, text, trust string, from, to int64, ct *opsCite) *caseReading {
		at, confidence := from/1000+off, "measured"
		if trust != opsRecorded {
			confidence = "inferred"
		}
		cite := caseCite{Item: it.ID, File: it.Name, T: at, What: "the capture"}
		if ct != nil && ct.File != "" {
			cite.What = opsOutPlace(*ct)
			for _, l := range ct.Excerpt {
				if l.Mark != "" {
					cite.Excerpt = k8sCutText(strings.TrimSpace(l.Text), 300)
				}
			}
		}
		out = append(out, caseReading{ID: it.ID + ":" + id, Kind: kind, Level: level, Topic: topic, Media: []string{it.Medium}, Items: []string{it.ID},
			Title: title, Text: text, At: at, Until: max(from, to)/1000 + off, Confidence: confidence, Cites: []caseCite{cite}})
		return &out[len(out)-1]
	}
	firstCite := func(l []opsCite) *opsCite {
		if len(l) == 0 {
			return nil
		}
		return &l[0]
	}
	for i, p := range ev.Problems {
		level := map[string]string{"critical": vsCrit, "warning": vsWarn}[p.Severity]
		kind := "finding"
		if level == "" {
			kind, level = "event", vsInfo
		}
		from, to := p.Since, ev.Taken
		if from == 0 || from > ev.Taken { // a deadline lies ahead: it is known at the capture
			from = ev.Taken
		}
		if !p.Now {
			to = from
		}
		trust, text := opsRecorded, opsOutSentence(p.Detail)
		var ct *opsCite
		for _, s := range p.Steps {
			if s.Trust != opsRecorded && s.Role != opsRisk {
				trust = opsInferred
			}
			if ct == nil {
				ct = firstCite(s.Evidence)
			}
			text += " " + map[string]string{opsCause: "Cause: ", opsConsequence: "Then: ", opsRisk: "Next: "}[s.Role] + opsOutStop(s.Title)
		}
		topic := caseTopicOf(p.Rule + " " + p.Title)
		x := add(fmt.Sprintf("problem-%d", i), kind, level, topic, "Capture: "+p.Title, strings.TrimSpace(text), trust, from, to, ct)
		if len(p.Next) > 0 {
			x.Advice = strings.TrimSpace(opsOutStop(p.Next[0].Title) + " " + p.Next[0].Text)
		}
		for j, s := range p.Steps {
			if s.At > 0 && s.Role != opsRisk {
				add(fmt.Sprintf("problem-%d-step-%d", i, j), "event", vsInfo, topic, s.Title, firstNonEmpty(s.Detail, s.Title), s.Trust, s.At, s.At, firstCite(s.Evidence))
			}
		}
	}
	for i, m := range ev.Moments {
		// A record that failed is an event here: the problem it belongs to is the finding.
		title := m.Text
		if m.Obj != nil && !strings.Contains(title, m.Obj.Name) {
			title = m.Obj.Name + ": " + title
		}
		add(fmt.Sprintf("moment-%d", i), "event", vsInfo, caseTopicOf(m.Kind+" "+m.Text), title, title, m.Trust, m.At, m.End, m.Cite)
	}
	if ev.Type != "moment" {
		add("taken", "event", vsInfo, "action", "The cluster was captured", opsOutStop(ev.Cluster+", "+ev.Headline)+" "+ev.Account, opsRecorded, ev.Taken, ev.Taken, nil)
	}
	if ev.Note != "" {
		at := ev.Taken
		if ev.At > 0 {
			at = ev.At
		}
		add("note", "event", vsInfo, "other", ev.Note, ev.Note, opsRecorded, at, at, nil)
	}
	return out
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "POST", Path: "/api/opsummary/case", Group: gOpSum, Handler: m((*App).handleOpsCase),
		Summary: "Send a capture to an investigation: {\"src\", \"cluster\", \"problem\" (one problem's id) or \"at\" (a moment of the timeline, ms; what was recorded within 30 s of it), \"caseId\" or \"title\" of a new one, \"note\"}. The capture is then kept for good."})
}
