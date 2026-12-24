package main

// logsummary_incidents.go — findings joined into incidents, and incidents into a story.
//
// A finding answers one question ("did a server stop abnormally?", "was there a primary?").
// One thing that happened usually answers several: a killed member is a crash, a lost member,
// time not serving and an election. Shown as four findings it reads as four problems (C20).
// An incident is the one thing, told as steps in time order, each step a record that can be
// opened. The story is one line per incident.
//
// This is the first form of the reconciler in the earlier plan (4.4): it joins findings that
// overlap in time on the same nodes. The exclusion and supersession rules come later; the
// joining alone already turns the corpus's 8- and 16-finding verdicts into a few incidents.

import (
	"fmt"
	"sort"
	"strings"
)

type lsStep struct {
	TS     float64 `json:"ts"`
	Src    int     `json:"src"`
	Ev     int     `json:"ev"`
	Line   int     `json:"line"`
	Kind   string  `json:"kind"` // recorded | absent
	Sev    string  `json:"sev"`
	Label  string  `json:"label"`
	Text   string  `json:"text,omitempty"`
	Approx bool    `json:"approx,omitempty"`
}

type lsIncident struct {
	ID           string      `json:"id"`
	Sev          string      `json:"sev"`
	Kind         string      `json:"kind"`
	Confidence   string      `json:"confidence,omitempty"`
	Title        string      `json:"title"`
	Summary      string      `json:"summary"`
	From         float64     `json:"from"`
	To           float64     `json:"to"`
	Sources      []int       `json:"sources"`
	Findings     []string    `json:"findings"`
	Steps        []lsStep    `json:"steps"`
	Alternatives []string    `json:"alternatives,omitempty"`
	Settle       []string    `json:"settle,omitempty"`
	Missing      []string    `json:"missing,omitempty"`
	Similar      []lsSimilar `json:"similar,omitempty"` // lab cases whose records it shares
}

// lsIncidentSlack is how far apart two findings may be and still be one incident: a killed
// member is declared gone by its peers seconds later, and restarts within half a minute.
const lsIncidentSlack = 60.0

// lsIncidentSplit is the gap between one finding's records past which they are two incidents.
const lsIncidentSplit = 600.0

// lsPerOccurrence are findings that count occurrences ("the primary changed 3 times"): each
// occurrence is its own incident, so a switchover and a failover a minute later are two
// stories, not one. lsOccurrenceSplit is the gap that separates occurrences.
var lsPerOccurrence = map[string]bool{"mongo-shard-no-primary": true, "pg-failover": true, "mongo-election": true, "mysql-redo-pressure": true}

const lsOccurrenceSplit = 30.0

// lsIncidentHeadline are findings that lead any incident they are part of.
var lsIncidentHeadline = map[string]bool{"pg-wal-full": true, "mongo-chained-stall": true, "pg-split-primary": true, "vk-manual-promotion": true, "vk-host-stall": true}

// lsBuildIncidents joins the bundle's dated findings into incidents, in time order.
func lsBuildIncidents(b *lsBundle) []lsIncident {
	ev := map[int]*lsEvent{}
	for i := range b.Events {
		ev[b.Events[i].No] = &b.Events[i]
	}
	type span struct {
		f        lsFinding
		from, to float64
		srcs     map[int]bool
		events   []int
	}
	byName := map[string]int{}
	for _, s := range b.Sources {
		byName[lsMongoShortHost(lsNode(b, s.Idx))] = s.Idx
	}
	var spans []span
	for _, f := range b.Finding {
		if f.At <= 0 || f.Kind == "note" || f.Kind == "observed" || f.Sev == lsSevOK || f.Sev == lsSevInfo {
			continue
		}
		if lsWindowWide(b, f) {
			continue
		}
		// A finding about the same kind of thing twice, far apart (two probe kills half an
		// hour apart), is two incidents: its records are split where they are more than
		// lsIncidentSplit apart, and each part joins what happened around it. Otherwise one
		// such finding bridges everything between, and creation and a later partition read
		// as one 40-minute incident.
		var parts [][]int
		var cited []*lsEvent
		for _, n := range f.Events {
			if e := ev[n]; e != nil {
				cited = append(cited, e)
			}
		}
		// Records from the cluster's creation do not stretch a finding that is mostly about
		// later: "replication broke and came back" at creation and again at a kill would
		// otherwise make creation and the kill one incident.
		if clo, chi := lsCreationWindow(b); clo != 0 {
			var later []*lsEvent
			for _, e := range cited {
				if e.TS < clo || e.TS > chi {
					later = append(later, e)
				}
			}
			if len(later) > 0 && len(later) < len(cited) {
				cited = later
				if f.At >= clo && f.At <= chi {
					f.At = later[0].TS
					for _, e := range later {
						if e.TS < f.At {
							f.At = e.TS
						}
					}
				}
			}
		}
		sort.SliceStable(cited, func(i, j int) bool { return cited[i].TS < cited[j].TS })
		gap := lsIncidentSplit
		if lsPerOccurrence[f.ID] {
			gap = lsOccurrenceSplit
		}
		for i, e := range cited {
			if i == 0 || e.TS-cited[i-1].TS > gap {
				parts = append(parts, nil)
			}
			parts[len(parts)-1] = append(parts[len(parts)-1], e.No)
		}
		if len(parts) == 0 {
			parts = [][]int{nil}
		}
		for pi, part := range parts {
			sp := span{f: f, from: f.At, to: f.At, srcs: map[int]bool{}, events: part}
			if f.Until > sp.to {
				sp.to = f.Until
			}
			if len(parts) > 1 {
				// Each part is its own records' span; the finding's At and Until belong to
				// the part they fall in.
				first := ev[part[0]].TS
				sp.from, sp.to = first, first
				if pi == 0 && f.At > 0 && f.At < first {
					sp.from = f.At
				}
				if f.Until > 0 && f.Until >= first && (pi == len(parts)-1 || f.Until < ev[parts[pi+1][0]].TS) {
					sp.to = f.Until
				}
			}
			for _, n := range part {
				e := ev[n]
				// A member the record says was lost is involved too: the peers' "pxc-1 is
				// gone" and pxc-1's own restart are one incident.
				for _, l := range e.Lost {
					if s, ok := byName[lsMongoShortHost(lsName(b, l))]; ok {
						sp.srcs[s] = true
					}
				}
				if e.TS > 0 && e.TS < sp.from {
					sp.from = e.TS
				}
				end := e.TS
				if e.EndTS > end {
					end = e.EndTS
				}
				if end > sp.to {
					sp.to = end
				}
				sp.srcs[e.Src] = true
			}
			if len(parts) == 1 {
				for _, s := range f.Sources {
					sp.srcs[s] = true
				}
			}
			spans = append(spans, sp)
		}
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].from < spans[j].from })

	// Join: same nodes (any shared source), overlapping within the slack.
	type group struct {
		members  []span
		from, to float64
		srcs     map[int]bool
	}
	var groups []*group
	for _, sp := range spans {
		var into *group
		for _, g := range groups {
			if sp.from > g.to+lsIncidentSlack || sp.to < g.from-lsIncidentSlack {
				continue
			}
			shared := false
			for s := range sp.srcs {
				if g.srcs[s] {
					shared = true
				}
			}
			if shared || len(sp.srcs) == 0 {
				into = g
				break
			}
		}
		if into == nil {
			into = &group{from: sp.from, to: sp.to, srcs: map[int]bool{}}
			groups = append(groups, into)
		}
		into.members = append(into.members, sp)
		if sp.from < into.from {
			into.from = sp.from
		}
		if sp.to > into.to {
			into.to = sp.to
		}
		for s := range sp.srcs {
			into.srcs[s] = true
		}
	}

	var out []lsIncident
	for i, g := range groups {
		// The lead: worst first, then the most specific claim (inferred over recorded, since
		// an inference is the reading that explains the records; a server's end does too, also
		// when its own log records it), then the earliest.
		explains := func(f lsFinding) bool { return f.Kind == "inferred" || f.ID == "crash" }
		lead := g.members[0].f
		// Some findings are the point of any incident they are in, whatever came first: two
		// primaries is the story; the crash and the failover that led to it are its steps.
		for _, m := range g.members {
			if lsIncidentHeadline[m.f.ID] {
				lead = m.f
			}
		}
		for _, m := range g.members[1:] {
			if lsIncidentHeadline[lead.ID] {
				break
			}
			if lsSevRank[m.f.Sev] > lsSevRank[lead.Sev] ||
				(lsSevRank[m.f.Sev] == lsSevRank[lead.Sev] && explains(m.f) && !explains(lead)) {
				lead = m.f
			}
		}
		inc := lsIncident{
			ID: fmt.Sprintf("inc-%d", i+1), Sev: lead.Sev, Kind: lead.Kind, Confidence: lead.Confidence,
			From: g.from, To: g.to,
		}
		seenA, seenS, seenM, seenF := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
		cited := map[int]bool{}
		for _, m := range g.members {
			if !seenF[m.f.ID] {
				seenF[m.f.ID] = true
				inc.Findings = append(inc.Findings, m.f.ID)
			}
			for _, a := range m.f.Alternatives {
				if !seenA[a] {
					seenA[a] = true
					inc.Alternatives = append(inc.Alternatives, a)
				}
			}
			for _, c := range m.f.Settle {
				if !seenS[c] {
					seenS[c] = true
					inc.Settle = append(inc.Settle, c)
				}
			}
			for _, x := range m.f.Missing {
				if !seenM[x] {
					seenM[x] = true
					inc.Missing = append(inc.Missing, x)
				}
			}
			for _, n := range m.events {
				cited[n] = true
			}
		}
		for s := range g.srcs {
			inc.Sources = append(inc.Sources, s)
		}
		sort.Ints(inc.Sources)
		// An incident that restarts a node ends when that node is back, not at its start-up:
		// "rejoined and synced at 16:08:48" is the end of a kill's story.
		for _, e := range b.Events {
			if !g.srcs[e.Src] || e.TS < g.from || e.TS > g.to+120 || !lsIsStart(e.Label) {
				continue
			}
			for _, o := range b.Events {
				if o.Src == e.Src && o.TS > e.TS && o.TS-e.TS < 120 && lsIsBack(o.Label) {
					if o.TS > g.to {
						g.to = o.TS
						inc.To = o.TS
					}
					break
				}
			}
		}
		// Steps: what the findings cite, plus the involved nodes' lifecycle records in the
		// span (a stop, a start, the absent shutdown), which is what makes it a sequence.
		for _, e := range b.Events {
			if e.TS < g.from-5 || e.TS > g.to+5 || !g.srcs[e.Src] {
				continue
			}
			life := e.Reading != "" || e.Label == lsLabelEndedSilently || lsIsMilestone(e.Label)
			if !cited[e.No] && !life {
				continue
			}
			st := lsStep{TS: e.TS, Src: e.Src, Ev: e.No, Line: e.Line, Kind: "recorded", Sev: e.Sev,
				Label: e.Label, Approx: e.Approx}
			st.Text = e.Reading
			if st.Text == "" && e.Message != "" && e.Message != e.Label {
				st.Text = e.Message
			}
			if e.Label == lsLabelEndedSilently || e.Label == "Shutdown did not finish" {
				st.Kind = "absent"
				if e.Settled != "" && e.Settled != "not-systemd" && e.Settled != "stop" {
					st.Kind = "recorded" // the host recorded what the database could not
				}
			}
			inc.Steps = append(inc.Steps, st)
		}
		lsPlaceAbsent(b, inc.Steps)
		sort.SliceStable(inc.Steps, func(i, j int) bool { return inc.Steps[i].TS < inc.Steps[j].TS })
		if len(inc.Steps) > 24 {
			inc.Steps = lsThinSteps(inc.Steps, 24)
		}
		inc.Title = lsIncidentTitle(b, lead, inc)
		inc.Summary = lsFirstSentence(lead.Detail)
		if ends := lsHangEnds(b, inc); lead.ID == "crash" && ends != "" {
			inc.Summary = ends // the finding tells every such end in the bundle
		}
		// An incident that is only a change of primary, and the change was asked for, is a
		// switchover: say so, rather than the count the finding gives for the whole bundle.
		if lsOnlyPrimaryChange(inc.Findings) {
			if sw, _ := lsSwitchovers(b, inc, nil); len(sw) == 1 {
				inc.Title = "A planned switchover to " + sw[0].Node
				inc.Summary = sw[0].Why
				inc.Sev = lsSevInfo
			}
		}
		eng := ""
		for _, s := range b.Sources {
			if len(inc.Sources) > 0 && s.Idx == inc.Sources[0] {
				eng = s.Engine
			}
		}
		inc.Similar = lsFindSimilar(eng, inc, b.LabCase)
		out = append(out, inc)
	}
	return out
}

func lsOnlyPrimaryChange(ids []string) bool {
	for _, id := range ids {
		if id != "pg-failover" && id != "mongo-election" && id != "vk-failover" {
			return false
		}
	}
	return len(ids) > 0
}

// lsThinSteps keeps the first, the last, every absent and non-routine step, and as many of
// the rest as fit.
func lsThinSteps(steps []lsStep, max int) []lsStep {
	keep := make([]bool, len(steps))
	n := 0
	mark := func(i int) {
		if !keep[i] && n < max {
			keep[i] = true
			n++
		}
	}
	mark(0)
	mark(len(steps) - 1)
	for i, s := range steps {
		if s.Kind == "absent" || s.Sev == lsSevBad {
			mark(i)
		}
	}
	for i, s := range steps {
		if s.Sev == lsSevWarn {
			mark(i)
		}
	}
	for i := range steps {
		mark(i)
	}
	var out []lsStep
	for i, s := range steps {
		if keep[i] {
			out = append(out, s)
		}
	}
	return out
}

// lsIncidentTitle names an incident by what happened and to whom.
func lsIncidentTitle(b *lsBundle, lead lsFinding, inc lsIncident) string {
	var names []string
	for _, s := range inc.Sources {
		names = append(names, lsNode(b, s))
	}
	who := strings.Join(names, ", ")
	killed, restarted := "", ""
	how := "ended without a shutdown (killed or lost power)"
	for _, st := range inc.Steps {
		if st.Kind == "absent" && st.Label == lsLabelEndedSilently {
			killed, how = lsNode(b, st.Src), "ended without a shutdown (killed or lost power)"
		}
		for _, e := range b.Events {
			if e.No != st.Ev || killed != "" || !lsRecordedCrash(e) {
				continue
			}
			killed = lsNode(b, st.Src)
			switch sig := strings.TrimPrefix(st.Label, "Server crashed — "); {
			case e.hang:
				how = "was ended by InnoDB itself after a hang"
				if s := lsHangSignal(b, e); s != "" {
					how += " (" + s + ")"
				}
			case sig != st.Label:
				how = "crashed (" + sig + ")"
			default:
				how = "crashed"
			}
		}
		if killed != "" && lsNode(b, st.Src) == killed && lsIsStart(st.Label) {
			restarted = "and started again"
		}
	}
	switch {
	case killed != "":
		t := killed + " " + how
		if restarted != "" {
			t += " " + restarted
		}
		return t
	case strings.HasPrefix(lead.ID, "replication-stopped"), strings.HasPrefix(lead.ID, "replication-broken"),
		strings.HasPrefix(lead.ID, "vk-"), strings.HasPrefix(lead.ID, "mongo-"), strings.HasPrefix(lead.ID, "pg-"):
		return lead.Title
	}
	if who != "" && !strings.Contains(lead.Title, who) && len(inc.Sources) <= 3 {
		return lead.Title + " · " + who
	}
	return lead.Title
}

func lsFirstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ". "); i > 0 && i < 400 {
		return s[:i+1]
	}
	if len(s) > 400 {
		return s[:397] + "…"
	}
	return s
}

// lsPlaceAbsent dates an absent end by its peers. "Ended without a shutdown record" sits just
// before the restart in the node's own file, but the process ended earlier: the peers say
// when they lost it. The step moves to just before the first peer record that names the node
// as gone, and says the time is bounded rather than recorded.
func lsPlaceAbsent(b *lsBundle, steps []lsStep) {
	ev := map[int]*lsEvent{}
	for i := range b.Events {
		ev[b.Events[i].No] = &b.Events[i]
	}
	for i := range steps {
		if steps[i].Kind != "absent" && (ev[steps[i].Ev] == nil || ev[steps[i].Ev].Label != lsLabelEndedSilently) {
			continue
		}
		node := lsMongoShortHost(lsNode(b, steps[i].Src))
		for _, o := range steps {
			e := ev[o.Ev]
			if e == nil || o.Src == steps[i].Src || o.TS >= steps[i].TS {
				continue
			}
			named := false
			for _, l := range e.Lost {
				if lsMongoShortHost(lsName(b, l)) == node {
					named = true
				}
			}
			if !named {
				continue
			}
			steps[i].Text = fmt.Sprintf("Ended before %s, when %s declared it gone; its last record before that was earlier. A clean stop always writes a shutdown record, and there is none.",
				lsClock(o.TS), lsNode(b, o.Src))
			if me := ev[steps[i].Ev]; me != nil && me.Settled != "" {
				steps[i].Text += " " + me.Reading
			}
			steps[i].TS = o.TS - 0.001
			steps[i].Approx = true
			break
		}
	}
}

// lsIsBack names the records that say a server is serving again.
func lsIsBack(label string) bool {
	switch label {
	case "Synced and serving", "Server ready for connections", "Replica connected to its source",
		"Became SECONDARY", "Became PRIMARY", "Ready for connections", "Ready — accepting connections",
		"Ready — accepting writes", "Ready — read-only (a standby)":
		return true
	}
	return strings.HasPrefix(label, "Server ready")
}

// lsIsMilestone names records worth a step whether or not a finding cites them.
func lsIsMilestone(label string) bool {
	switch label {
	case "Demoting — trying to keep a partial resync possible", "Told to follow a new primary",
		"Promoted to primary by hand", "The link to the primary broke", "A replica disconnected",
		"Not safe to bootstrap", "State transfer complete", "Synced and serving", "Joining: state transfer starting",
		"Server ready for connections", "Replica connected to its source", "Crash recovery running":
		return true
	}
	return false
}

// lsWindowWide says a finding describes the whole window rather than a moment in it: no
// records of its own, and dated from its sources' first line to their last (a per-member
// total such as "60% of slow-operation time was spent waiting"). Joined into incidents, one
// of these made a member's two hours one incident (lab-mg, read live from set creation).
func lsWindowWide(b *lsBundle, f lsFinding) bool {
	if len(f.Events) > 0 || f.Until <= f.At {
		return false
	}
	lo, hi := 0.0, 0.0
	for _, s := range b.Sources {
		if len(f.Sources) > 0 && !lsHasInt(f.Sources, s.Idx) {
			continue
		}
		if lo == 0 || s.FirstTS < lo {
			lo = s.FirstTS
		}
		if s.LastTS > hi {
			hi = s.LastTS
		}
	}
	span := hi - lo
	// A total over a long stretch (scans at 05:52 and again at 06:55) is the workload's
	// shape, not a moment: it would join everything between into one incident.
	return (span > 600 && f.Until-f.At >= 0.9*span) || f.Until-f.At > 600
}

func lsHasInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
