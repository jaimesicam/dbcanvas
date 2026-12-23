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

// opdkeepcase.go: passes, a stop or a snapshot as evidence in an investigation (cases.go), one item
// each, on the investigation's clock beside logs and packets. What is sent is kept for good first,
// so that the item's link goes on working; the item holds the whole of it, and its report, so it
// also travels with an exported investigation.

const opdEvidenceFormat = "dbcanvas-operator-1"

type opdEvidence struct {
	Format      string       `json:"format"`
	Type        string       `json:"type"` // pass | stop | snapshot
	Src         string       `json:"src"`
	Cluster     string       `json:"cluster"`
	Operator    string       `json:"operator,omitempty"`
	OperatorVer string       `json:"operatorVer,omitempty"`
	Note        string       `json:"note,omitempty"`
	From        int64        `json:"from"` // ms, UTC
	To          int64        `json:"to"`
	Pass        *opdPass     `json:"pass,omitempty"`
	Stop        *opdStop     `json:"stop,omitempty"`
	Snapshot    *opdSnapshot `json:"snapshot,omitempty"`
	Report      string       `json:"report"` // Markdown
}

// opdPageLink is the page's address of a kept thing, written as the page writes its own
// (web/src/lib/opdLink.js). Every session numbers its stops from 1, so a stop also says when it was.
func opdPageLink(src string, t *opdKeptThing) string {
	enc := func(s string) string {
		return strings.NewReplacer("+", "%20", "%2F", "/", "%3A", ":", "%40", "@").Replace(url.QueryEscape(s))
	}
	href := "#diagnose/k8s-debugger?src=" + enc(src)
	switch t.Type {
	case opdThingStop:
		return href + fmt.Sprintf("&stop=%d&at=%d", t.Stop.N, t.At)
	case opdThingSnapshot:
		return href + "&snapshot=" + enc(strings.TrimPrefix(t.ID, "snapshot:"))
	}
	return href + "&pass=" + enc(t.ID)
}

func opdEvidenceOf(t *opdKeptThing, src string, m opdKeepMeta, note string, now time.Time) *opdEvidence {
	ev := &opdEvidence{Format: opdEvidenceFormat, Type: t.Type, Src: src, Cluster: m.Label, Operator: m.Operator, OperatorVer: m.OperatorVer,
		Note: k8sCutText(strings.TrimSpace(note), k8sMarkMax), From: t.At, To: t.At, Pass: t.Pass, Stop: t.Stop, Snapshot: t.Snapshot}
	of := opdReportOf{Label: m.Label, Operator: m.Operator, OperatorVer: m.OperatorVer, Now: now, Link: opdPageLink(src, t)}
	switch {
	case t.Pass != nil:
		if t.Pass.DurMs > 0 {
			ev.To += int64(t.Pass.DurMs)
		}
		ev.Report = opdPassReport(t.Pass, of)
	case t.Stop != nil:
		if t.Stop.Until > t.Stop.At {
			ev.To = t.Stop.Until
		}
		ev.Report = opdStopReport(t.Stop, of, nil)
	case t.Snapshot != nil:
		ev.Report = opdSnapshotReport(t.Snapshot, of)
	}
	return ev
}

func opdEvidenceUpload(ev *opdEvidence, t *opdKeptThing) caseUpload {
	f := &caseFacts{OwnFrom: ev.From / 1000, OwnTo: (ev.To + 999) / 1000, Zone: "Z", ZoneOK: true, ZoneHow: "the operator's times are UTC"}
	what := ""
	switch {
	case ev.Pass != nil:
		p := ev.Pass
		f.Lines = len(p.Log)
		what = "pass over " + p.Object + " at " + opdClock(p.Start)
		f.Summary = firstNonEmpty(p.Story, p.Did, what)
		if p.Why.Text != "" {
			f.Notes = append(f.Notes, "Why it ran: "+opdWhyText(p.Why))
		}
		for _, c := range p.Calls {
			if !opdIsWrite(c) || c.Noop {
				continue
			}
			if len(f.Notes) == 12 {
				f.Notes = append(f.Notes, "and more")
				break
			}
			f.Notes = append(f.Notes, opdClock(p.Start+c.StartUS/1000)+" "+opdCallText(c))
		}
		if p.Err != "" {
			f.Notes = append(f.Notes, "It returned an error: "+k8sCutText(p.Err, 300))
		}
	case ev.Stop != nil:
		what = fmt.Sprintf("stop %d at %s", ev.Stop.N, opdClock(ev.Stop.At))
		f.Summary = "The operator was stopped " + opdStopPlace(ev.Stop) + ", for " + opdStopLong(ev.Stop)
		if ev.Stop.Until <= 0 {
			f.Summary = "The operator was stopped " + opdStopPlace(ev.Stop)
		}
	case ev.Snapshot != nil:
		what = "snapshot at " + opdClock(ev.Snapshot.At)
		f.Summary = firstNonEmpty(ev.Snapshot.Verdict, fmt.Sprintf("%d goroutines", ev.Snapshot.Total))
	}
	f.Summary = k8sCutText(f.Summary, 600)
	if ev.Note != "" {
		f.Notes = append([]string{ev.Note}, f.Notes...)
	}
	data, _ := json.MarshalIndent(ev, "", " ")
	return caseUpload{Name: orDefault(caseSlug(ev.Cluster+" "+what), "operator") + ".operator.json", Data: data, Medium: medOperator, Facts: f,
		Link: &caseLink{Kind: "operator", Href: opdPageLink(ev.Src, t), Label: strings.TrimPrefix(ev.Cluster+", "+what, ", ")}}
}

type opdCaseReq struct {
	Src      string          `json:"src"`
	IDs      []string        `json:"ids"`
	Stop     json.RawMessage `json:"stop"` // its number, or its id
	Snapshot string          `json:"snapshot"`
	CaseID   int64           `json:"caseId"` // 0: a new investigation
	Title    string          `json:"title"`  // of a new one
	Note     string          `json:"note"`
}

const opdCaseMost = 50

type opdCaseSent struct {
	CaseID  int64    `json:"caseId"`
	Title   string   `json:"title"`
	Added   []string `json:"added"`
	Skipped []string `json:"skipped"`
	Links   []string `json:"links"`
}

func (a *App) handleOpdPassCase(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req opdCaseReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<17)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	k, ok := a.opdKeepSource(w, r, req.Src)
	if !ok {
		return
	}
	out, code, err := a.opdSendCase(u, k, req)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *App) opdSendCase(u User, k *opdKeepSrc, req opdCaseReq) (*opdCaseSent, int, error) {
	var refs [][2]string // type, reference
	for _, id := range req.IDs {
		refs = append(refs, [2]string{opdThingPass, id})
	}
	if s := opdRawRef(req.Stop); s != "" {
		refs = append(refs, [2]string{opdThingStop, s})
	}
	if req.Snapshot != "" {
		refs = append(refs, [2]string{opdThingSnapshot, req.Snapshot})
	}
	switch {
	case len(refs) == 0:
		return nil, http.StatusBadRequest, errors.New("nothing to send: name passes in ids, a stop or a snapshot")
	case len(refs) > opdCaseMost:
		return nil, http.StatusBadRequest, fmt.Errorf("at most %d at once", opdCaseMost)
	}
	title := ""
	if req.CaseID != 0 {
		c, err := a.store.CaseGet(u.ID, req.CaseID)
		if err != nil {
			return nil, http.StatusNotFound, errors.New("no such investigation")
		}
		title = c.Title
	}
	var ups []caseUpload
	var links, missing []string
	for _, ref := range refs {
		t := a.opdFindThing(k, ref[0], ref[1])
		if t == nil {
			missing = append(missing, ref[0]+" "+ref[1]+" (it is not there any more)")
			continue
		}
		if err := a.opdKeepThing(k.Src, t, u.Username); err != nil {
			return nil, http.StatusInternalServerError, fmt.Errorf("it could not be kept: %w", err)
		}
		t.maskThing()
		ups = append(ups, opdEvidenceUpload(opdEvidenceOf(t, k.Src, k.Meta, req.Note, time.Time{}), t))
		links = append(links, opdPageLink(k.Src, t))
	}
	if len(ups) == 0 {
		return nil, http.StatusNotFound, errors.New("nothing was sent: " + strings.Join(missing, "; "))
	}
	cid := req.CaseID
	if cid == 0 {
		if title = strings.TrimSpace(req.Title); title == "" {
			title = "Operator of " + firstNonEmpty(k.Meta.Label, k.Src)
		}
		title = k8sCutText(title, caseMaxTitle)
		id, err := a.store.CaseCreate(u.ID, caseRecord{Title: title, Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}})
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		cid = id
	}
	added, skipped, err := a.caseAdd(u, cid, ups, "", []string{"operator"})
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	return &opdCaseSent{CaseID: cid, Title: title, Added: coreNonNil(added), Skipped: coreNonNil(append(skipped, missing...)), Links: links}, 0, nil
}

// caseReadOperator gives an investigation what the operator did, on its clock.
func caseReadOperator(c *caseRecord, it caseItem) []caseReading {
	var ev opdEvidence
	if json.Unmarshal(caseItemBytes(c.ID, it), &ev) != nil || ev.Format != opdEvidenceFormat {
		return nil
	}
	off := it.Clock.Offset
	var out []caseReading
	add := func(id, kind, level, topic, title, text, confidence string, from, to int64, cite string) {
		at := from/1000 + off
		out = append(out, caseReading{ID: it.ID + ":" + id, Kind: kind, Level: level, Topic: topic, Media: []string{it.Medium}, Items: []string{it.ID},
			Title: title, Text: text, At: at, Until: to/1000 + off, Confidence: confidence, Cites: []caseCite{{Item: it.ID, File: it.Name, T: at, What: cite}}})
	}
	level := map[string]string{"danger": vsCrit, "warn": vsWarn}
	graded := func(tone string) (kind, lvl string) {
		if l := level[tone]; l != "" {
			return "finding", l
		}
		return "event", vsInfo
	}
	switch {
	case ev.Pass != nil:
		p := ev.Pass
		confidence := "measured"
		if p.How != "traced" || p.Why.How == "inferred" {
			confidence = "inferred"
		}
		kind, lvl := graded(p.Tone)
		text := firstNonEmpty(p.Story, p.Did)
		if p.Why.Text != "" && p.Story == "" {
			text += ". Why it ran: " + opdWhyText(p.Why)
		}
		if p.Err != "" && !strings.Contains(text, p.Err) {
			text += ". It returned: " + p.Err
		}
		topic := "action"
		if p.Err != "" {
			topic = caseTopicOf(p.Err)
		}
		add("pass", kind, lvl, topic, "Operator, "+p.Object+": "+firstNonEmpty(p.Did, "one pass"), text, confidence, ev.From, ev.To, "a pass of "+p.Controller)
		for i, call := range p.Calls {
			if !opdIsWrite(call) || call.Noop && call.Err == "" {
				continue
			}
			at := p.Start + call.StartUS/1000
			end := at
			if call.DurUS > 0 {
				end += call.DurUS / 1000
			}
			if call.Err != "" {
				add(fmt.Sprintf("call-%d", i), "finding", vsWarn, "action", "Operator could not "+opdCallText(call), call.Err, "measured", at, end, "a call the operator made")
				continue
			}
			add(fmt.Sprintf("call-%d", i), "event", vsInfo, "action", "Operator: "+opdCallText(call), k8sCutText(opdDiffChanged(call.Diff), 600), "measured", at, end, "a call the operator made")
		}
		n := 0
		for i, l := range p.Log {
			if l.Level != "error" {
				continue
			}
			if n++; n > 20 {
				break
			}
			add(fmt.Sprintf("log-%d", i), "finding", vsWarn, caseTopicOf(l.Msg+" "+l.Err), "Operator log: "+l.Msg, firstNonEmpty(l.Err, l.Msg), "measured", l.At, l.At, "the operator's log")
		}
	case ev.Stop != nil:
		text := "While it was stopped it managed nothing: what the cluster did not do in this time may be the debugger's doing."
		add("stop", "event", vsInfo, "action", "The operator was stopped by a debugger", it.Facts.Summary+". "+text, "measured", ev.From, ev.To, "a stop of the debugger")
	case ev.Snapshot != nil:
		kind, lvl := graded(ev.Snapshot.Tone)
		add("snapshot", kind, lvl, "waiting", "What the operator was waiting for", firstNonEmpty(ev.Snapshot.Verdict, it.Facts.Summary), "measured", ev.From, ev.To, "a snapshot of its goroutines")
	}
	if ev.Note != "" {
		add("note", "event", vsInfo, "other", ev.Note, ev.Note, "measured", ev.From, ev.To, "a note")
	}
	return out
}

// opdDiffChanged are the lines of a difference that differ.
func opdDiffChanged(l []opdDiffLine) string {
	var out []string
	for _, d := range l {
		if d.Op == "+" || d.Op == "-" {
			out = append(out, d.Op+" "+strings.TrimSpace(d.Text))
		}
	}
	return strings.Join(out, "\n")
}
