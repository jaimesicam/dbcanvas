package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// k8sevidence.go: "Send to an investigation" from Kubernetes States: a window of the recording, a
// moment, or one object at a moment, as an evidence item like any other (cases.go). A running
// cluster's recording is trimmed as it goes, so the window is kept first and the item links to
// that. The item also holds the reading itself: it travels with an exported investigation and
// outlives the recording.

const k8sEvidenceFormat = "dbcanvas-k8s-states-1"

type k8sEvidence struct {
	Format   string        `json:"format"`
	Cluster  string        `json:"cluster"`
	Src      string        `json:"src"`
	From     int64         `json:"from"` // ms, UTC
	To       int64         `json:"to"`
	At       int64         `json:"at,omitempty"`
	Note     string        `json:"note,omitempty"`
	Object   string        `json:"object,omitempty"` // "Pod pxc/cluster1-pxc-2"
	UID      string        `json:"uid,omitempty"`
	YAML     string        `json:"yaml,omitempty"`
	Unwell   []k3dStateObj `json:"notHealthy,omitempty"` // a moment: what was amber or red
	Happened []k8sStretch  `json:"happened"`
	Gaps     []k8sGap      `json:"notWatched"`
	Marks    []k8sEntry    `json:"marks"`
	Entries  []k8sEntry    `json:"entries"`
	Left     int           `json:"entriesLeftOut,omitempty"`
}

const (
	k8sEvidenceEntries = 5000
	k8sEvidenceBefore  = 10 * 60 * 1000 // kept around a moment, ms
	k8sEvidenceAfter   = 5 * 60 * 1000
)

type k8sEvidenceReq struct {
	Investigation int64  `json:"investigation"`
	From          int64  `json:"from"`
	To            int64  `json:"to"`
	At            int64  `json:"at"`
	UID           string `json:"uid"`
	Name          string `json:"name"`
	Note          string `json:"note"`
}

func (a *App) handleK8sEvidence(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	u, _ := a.currentUser(r)
	var req k8sEvidenceReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	out, code, err := a.k8sSendEvidence(r.Context(), u, s, req)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

type k8sEvidenceSent struct {
	Case struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
	} `json:"case"`
	Added     []string `json:"added"`
	Skipped   []string `json:"skipped"`
	Recording *k8sKept `json:"recording"`
	Link      string   `json:"link"`
}

// k8sSendEvidence keeps what must be kept, reads it and adds it to the investigation.
func (a *App) k8sSendEvidence(ctx context.Context, u User, s *k8sSource, req k8sEvidenceReq) (*k8sEvidenceSent, int, error) {
	c, err := a.store.CaseGet(u.ID, req.Investigation)
	if err != nil {
		return nil, http.StatusNotFound, errors.New("no such investigation")
	}
	var kept *k8sKept
	src, label := s.ID, s.Label
	j := s.Journal()
	if j == nil && s.hasTime() {
		return nil, http.StatusServiceUnavailable, errors.New("the recording could not be opened")
	}
	if j != nil {
		first, last := j.span()
		if s.target != nil {
			last = time.Now().UnixMilli()
		}
		if req.At > 0 || req.UID != "" {
			if req.At <= 0 {
				req.At = last
			}
			req.From, req.To = req.At-k8sEvidenceBefore, min64(req.At+k8sEvidenceAfter, last)
		}
		if req.From <= 0 || req.From < first {
			req.From = first
		}
		if req.To <= 0 || req.To > last {
			req.To = last
		}
		if req.To < req.From || (req.At > 0 && req.At < first) {
			return nil, http.StatusConflict, errors.New("that is no longer in the recording")
		}
		if s.target != nil {
			k, err := a.k8sKeepWindow(s, j, req.From, req.To, orDefault(strings.TrimSpace(req.Name), "For "+c.Title), u.Username)
			if err != nil {
				return nil, http.StatusConflict, errors.New("keep the recording: " + err.Error())
			}
			kept, src = &k, k.Src
			if j, err = k8sOpenKept(k8sKeptDir(k.ID)); err != nil {
				a.k8sDropKept(k.ID)
				return nil, http.StatusInternalServerError, err
			}
		} else if id := strings.TrimPrefix(s.ID, "rec:"); id != s.ID {
			var n int64
			fmt.Sscan(id, &n)
			if k, err := a.store.K8sRecording(n); err == nil {
				label = orDefault(k.Label, k.Name)
			}
		}
	}
	undo := func() {
		if kept != nil {
			a.k8sDropKept(kept.ID)
		}
	}
	var m *k8sMoment
	if req.At > 0 || req.UID != "" || j == nil {
		if j != nil {
			m = j.moment(req.At)
		} else if m, err = s.Moment(ctx, 0); err != nil {
			return nil, http.StatusBadGateway, err
		} else {
			req.At = m.At.UnixMilli()
			req.From, req.To = req.At, req.At
		}
	}
	ev, err := k8sEvidenceOf(j, m, s.Operator, s.Namespace, req)
	if err != nil {
		undo()
		return nil, http.StatusNotFound, err
	}
	ev.Cluster, ev.Src = label, src
	up := k8sEvidenceUpload(ev, strings.TrimSpace(req.Name))
	added, skipped, err := a.caseAdd(u, c.ID, []caseUpload{up}, "", []string{"kubernetes-states"})
	if err != nil || len(added) == 0 {
		undo()
		kept = nil
	}
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	out := &k8sEvidenceSent{Added: coreNonNil(added), Skipped: coreNonNil(skipped), Recording: kept}
	out.Case.ID, out.Case.Title = c.ID, c.Title
	if up.Link != nil && len(added) > 0 {
		out.Link = up.Link.Href
	}
	return out, 0, nil
}

// k8sEvidenceOf reads what is sent. j is nil for a capture; m is the moment, nil for a window.
func k8sEvidenceOf(j *k8sJournal, m *k8sMoment, operator, namespace string, req k8sEvidenceReq) (*k8sEvidence, error) {
	ev := &k8sEvidence{Format: k8sEvidenceFormat, From: req.From, To: req.To, At: req.At, UID: req.UID, Note: k8sCutText(strings.TrimSpace(req.Note), k8sMarkMax),
		Happened: []k8sStretch{}, Gaps: []k8sGap{}, Marks: []k8sEntry{}, Entries: []k8sEntry{}}
	if m != nil && req.UID != "" {
		it := m.item(req.UID)
		if it == nil {
			return nil, errors.New("that object is not in the cluster at this moment")
		}
		ev.Object = it.Kind + " " + strings.TrimPrefix(it.Metadata.Namespace+"/"+it.Metadata.Name, "/")
		ev.YAML = k8sYAML(it.Raw, true)
	} else if m != nil {
		for _, o := range m.objects() {
			if o.Tone == toneWarn || o.Tone == toneBad {
				ev.Unwell = append(ev.Unwell, o)
			}
		}
	}
	if j == nil {
		return ev, nil
	}
	t := k8sTimelineOf(j, operator, namespace, req.From, req.To, 1)
	ev.Happened, ev.Gaps, ev.Marks = t.Bursts, t.Gaps, t.Marks
	for _, e := range j.between(req.From, req.To) {
		if e.Quiet || e.Op == jBase || e.saysMoment() || (req.UID != "" && e.UID != req.UID) {
			continue
		}
		if len(ev.Entries) == k8sEvidenceEntries {
			ev.Left++
			continue
		}
		e.Off, e.Len = 0, 0
		ev.Entries = append(ev.Entries, e)
	}
	return ev, nil
}

// k8sEvidenceUpload is the item: its time on the investigation's clock, what it says in short, and
// the way back to the board.
func k8sEvidenceUpload(ev *k8sEvidence, name string) caseUpload {
	clock := func(ms int64) string { return time.UnixMilli(ms).UTC().Format("15:04:05") }
	what, summary := "", ""
	f := &caseFacts{OwnFrom: ev.From / 1000, OwnTo: (ev.To + 999) / 1000, Zone: "Z", ZoneOK: true, ZoneHow: "the recording's times are UTC", Lines: len(ev.Entries)}
	at := ev.At
	switch {
	case ev.Object != "":
		what = ev.Object + " at " + clock(at)
		summary = what + ", as YAML, with " + k8sTally(len(ev.Entries), "change", "changes") + " around it"
	case at > 0:
		what = "the board at " + clock(at)
		summary = what + ": " + k8sTally(len(ev.Unwell), "object", "objects") + " not healthy"
	default:
		at = ev.From
		what = clock(ev.From) + " to " + clock(ev.To)
		summary = k8sTally(len(ev.Entries), "change", "changes") + ", " + what
	}
	if ev.At > 0 {
		f.OwnFrom, f.OwnTo = ev.At/1000, ev.At/1000
	}
	for _, b := range ev.Happened {
		if len(f.Notes) == 12 {
			f.Notes = append(f.Notes, fmt.Sprintf("and %d more", len(ev.Happened)-12))
			break
		}
		f.Notes = append(f.Notes, clock(b.From)+" "+b.Text)
	}
	if ev.Note != "" {
		f.Notes = append([]string{ev.Note}, f.Notes...)
	}
	f.Summary = summary
	data, _ := json.MarshalIndent(ev, "", " ")
	if name == "" {
		name = ev.Cluster + " " + what
	}
	up := caseUpload{Name: orDefault(caseSlug(name), "cluster") + ".k8s-states.json", Data: data, Medium: medK8sStates, Facts: f}
	if !strings.HasPrefix(ev.Src, "upload:") { // an upload is held for an hour; a link to it would not last
		// The source is written as it is: the page reads it with a query parser either way.
		href := "#diagnose/k8s?c=" + strings.ReplaceAll(url.QueryEscape(ev.Src), "%3A", ":") + fmt.Sprintf("&at=%d", at)
		if ev.UID != "" {
			href += "&o=" + url.QueryEscape(ev.UID)
		}
		up.Link = &caseLink{Kind: "k8s", Href: href, Label: ev.Cluster + ", " + what}
	}
	return up
}

// caseReadK8sStates gives an investigation what a recording says, on its clock.
func caseReadK8sStates(c *caseRecord, it caseItem) []caseReading {
	var ev k8sEvidence
	if json.Unmarshal(caseItemBytes(c.ID, it), &ev) != nil || ev.Format != k8sEvidenceFormat {
		return nil
	}
	off := it.Clock.Offset
	var out []caseReading
	add := func(id, kind, level, topic, title, text string, from, to int64, cite string) {
		at := from/1000 + off
		out = append(out, caseReading{ID: it.ID + ":" + id, Kind: kind, Level: level, Topic: topic, Media: []string{it.Medium}, Items: []string{it.ID},
			Title: title, Text: text, At: at, Until: to/1000 + off, Confidence: "measured",
			Cites: []caseCite{{Item: it.ID, File: it.Name, T: at, What: cite}}})
	}
	level := map[string]string{toneBad: vsCrit, toneWarn: vsWarn}
	for i, b := range ev.Happened {
		kind, lvl := "finding", level[b.Tone]
		if lvl == "" {
			kind, lvl = "event", vsInfo
		}
		topic := caseTopicOf(b.Kind)
		switch b.Kind {
		case "drain", "cordon", "scale", "rolling", "restore", "resize", "created", "deleted":
			topic = "action"
		}
		add(fmt.Sprintf("happened-%d", i), kind, lvl, topic, "Kubernetes: "+b.Text, ev.Cluster+": "+b.Text, b.From, b.To, "the change journal")
	}
	n := 0
	for i := range ev.Entries {
		e := &ev.Entries[i]
		if e.Op == jMod && e.Tone == toneBad && e.WasTone != toneBad {
			if n++; n > 40 {
				break
			}
			add(fmt.Sprintf("bad-%d", e.Seq), "finding", vsCrit, caseTopicOf(k8sEntryWords(e)), "Kubernetes: "+e.Kind+" "+e.Name+" broke", k8sEntryText(e), e.T, e.T, "the change journal")
		}
	}
	for i, m := range ev.Marks {
		if m.Text != "" {
			add(fmt.Sprintf("mark-%d", i), "event", vsInfo, "other", m.Text, strings.TrimSpace(m.Kind+" "+m.Name)+" "+m.Text, m.moment(), m.moment(), "a "+m.Op+" on the recording")
		}
	}
	for i, g := range ev.Gaps {
		add(fmt.Sprintf("gap-%d", i), "event", vsInfo, "other", "Kubernetes was not watched", "Nothing is known of the cluster for "+k8sSecs(g.To-g.From)+".", g.From, g.To, "the change journal")
	}
	return out
}
