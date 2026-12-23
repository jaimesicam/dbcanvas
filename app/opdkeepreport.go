package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// opdkeepreport.go: a pass, a stop, a snapshot or a whole session as one Markdown file, for a case
// note or an upstream bug report. Everything in it was masked when it was kept or read. Times are
// UTC, so that they match the operator's log.

// opdReportOf says whose it is.
type opdReportOf struct {
	Label       string // the stack and its cluster
	Operator    string
	OperatorVer string
	Now         time.Time
	Link        string // the page's address of what is reported
}

func (o opdReportOf) operator() string {
	name := k3dOperatorLabel(o.Operator)
	if o.Operator == "" {
		return ""
	}
	return strings.TrimSpace(name + " " + o.OperatorVer)
}

type opdMD struct{ strings.Builder }

func (b *opdMD) line(f string, a ...any) { fmt.Fprintf(b, f+"\n", a...) }

func (b *opdMD) facts(rows ...[2]string) {
	for _, r := range rows {
		if r[1] != "" {
			b.line("- **%s:** %s", r[0], opdMDText(r[1]))
		}
	}
	b.line("")
}

func (b *opdMD) table(head []string, rows [][]string) {
	cells := func(r []string) string {
		out := make([]string, len(r))
		for i, c := range r {
			out[i] = strings.ReplaceAll(opdMDText(c), "|", `\|`)
		}
		return "| " + strings.Join(out, " | ") + " |"
	}
	b.line("%s", cells(head))
	b.line("|%s", strings.Repeat(" --- |", len(head)))
	for _, r := range rows {
		b.line("%s", cells(r))
	}
	b.line("")
}

// fence puts a text in a block that nothing in it can close.
func (b *opdMD) fence(lang, text string) {
	f := "```"
	for strings.Contains(text, f) {
		f += "`"
	}
	b.line("%s%s\n%s\n%s\n", f, lang, strings.TrimRight(text, "\n"), f)
}

// opdMDText is a text on one line that Markdown shows as it is written. A leading run of
// no-break spaces, the depth of a row in a table, stays.
func opdMDText(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\n' || r == '\t' || r == '\r' }), " ")
	return strings.NewReplacer("<", "&lt;", "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`).Replace(s)
}

func opdWhen(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04:05.000") + " UTC"
}

func opdUS(us int64) string {
	if us < 0 {
		return "not known"
	}
	return opdDur(time.Duration(us) * time.Microsecond)
}

func opdMS(ms float64) string {
	if ms < 0 {
		return "not known"
	}
	return opdDur(time.Duration(ms * float64(time.Millisecond)))
}

func opdHow(how string) string {
	return map[string]string{"traced": "traced", "read": "read from the API server", "inferred": "inferred",
		"log": "read from the operator's log", "metrics": "read from the operator's metrics"}[how]
}

func opdWhyText(w opdWhy) string {
	s := firstNonEmpty(w.Text, w.Kind)
	if how := opdHow(w.How); s != "" && how != "" {
		s += " (" + how + ")"
	}
	if len(w.Candidates) > 1 {
		s += ". It could also be: " + strings.Join(w.Candidates, "; ")
	}
	return s
}

func (b *opdMD) end(of opdReportOf) {
	b.line("---\n")
	s := "Written by DBCanvas"
	if !of.Now.IsZero() {
		s += " on " + of.Now.UTC().Format("2006-01-02 15:04:05") + " UTC"
	}
	b.line("%s. Values that hold a secret are masked.", s)
}

// ---------------------------------------------------------------- a pass

func opdPassReport(p *opdPass, of opdReportOf) string {
	var b opdMD
	b.line("# One pass of %s over %s\n", opdMDText(firstNonEmpty(p.Controller, "the operator")), opdMDText(firstNonEmpty(p.Object, "an object")))
	b.passBody(p, of, "##")
	for _, h := range p.By {
		b.byHand(h, "##")
	}
	b.end(of)
	return b.String()
}

func (b *opdMD) byHand(h opdByHand, level string) {
	b.line("%s By hand: %s\n", level, opdMDText(h.Label))
	lang := h.Lang
	if lang == "dlv" {
		lang = "text"
	}
	b.fence(lang, h.Text)
}

func (b *opdMD) passBody(p *opdPass, of opdReportOf, h string) {
	stopped := ""
	if p.Stopped {
		stopped = "yes, so the times of this pass mean nothing"
	}
	paused := ""
	if p.PausedUS > 0 {
		paused = opdUS(p.PausedUS) + " in total, taken out of the times below"
	}
	known := opdHow(p.How)
	if p.How == "traced" {
		known += ". The operator is a debug build, which is slower than the release"
	}
	b.facts([2]string{"Cluster", of.Label}, [2]string{"Operator", of.operator()}, [2]string{"Began", opdWhen(p.Start)},
		[2]string{"Took", opdMS(p.DurMs)}, [2]string{"Why it ran", opdWhyText(p.Why)}, [2]string{"Did", p.Did},
		[2]string{"Runs again", p.Requeue}, [2]string{"Known from", known}, [2]string{"Paused by markers", paused},
		[2]string{"Stopped by a debugger", stopped}, [2]string{"reconcileID", p.ReconcileID}, [2]string{"Pass", p.ID}, [2]string{"On the page", of.Link})
	if p.Story != "" {
		b.line("%s What happened\n\n%s\n", h, opdMDText(p.Story))
	}
	if len(p.Chain) > 0 {
		b.line("%s The chain\n", h)
		for i, c := range p.Chain {
			s := opdMDText(c.Label)
			// The value often begins with the label, or is it.
			if v := strings.TrimSpace(strings.TrimPrefix(c.Value, c.Label)); v != "" {
				s += ": " + opdMDText(v)
			}
			if how := opdHow(c.How); how != "" {
				s += " (" + how + ")"
			}
			if at := opdCodePlace(c.File, c.Line); at != "" {
				s += ", " + opdMDText(at)
			}
			b.line("%d. %s", i+1, s)
		}
		b.line("")
	}
	if rows := opdWaterfallRows(p); len(rows) > 0 {
		b.line("%s Where the time went\n", h)
		b.table([]string{"From the start", "Took", "Share", "What", "Error"}, rows)
	}
	var writes, others [][]string
	same := map[string]int{} // kinds of the writes that changed nothing
	for _, c := range p.Calls {
		if opdIsWrite(c) && c.Noop && c.Err == "" {
			same[c.Kind]++
			continue
		}
		row := []string{opdUS(c.StartUS), opdCallText(c), c.Step, opdCodePlace(c.File, c.Line), firstNonEmpty(c.Err, map[bool]string{true: "changed nothing"}[c.Noop])}
		if opdIsWrite(c) {
			writes = append(writes, row)
		} else {
			others = append(others, row)
		}
	}
	head := []string{"From the start", "Call", "Step", "Code", "Result"}
	if len(writes) > 0 || len(same) > 0 {
		b.line("%s What the operator sent\n", h)
		if len(writes) > 0 {
			b.table(head, writes)
		}
		if n := 0; len(same) > 0 {
			kinds := []string{}
			for _, k := range sortedKeysOf(same) {
				n += same[k]
				kinds = append(kinds, k+map[bool]string{true: fmt.Sprintf(" %d times", same[k])}[same[k] > 1])
			}
			b.line("%d %s changed nothing: %s.\n", n, plural(n, "write", "writes"), opdMDText(strings.Join(kinds, ", ")))
		}
		for _, c := range p.Calls {
			if opdIsWrite(c) && len(c.Diff) > 0 {
				b.line("%s, what was there against what was sent:\n", opdMDText(opdCallText(c)))
				b.fence("diff", opdDiffAsText(c.Diff))
			}
		}
	}
	if len(others) > 0 {
		b.line("%s What it read, asked the database and ran in pods\n", h)
		if n := len(others) - 200; n > 0 {
			others = append(others[:200], []string{"", fmt.Sprintf("and %d more", n), "", "", ""})
		}
		b.table(head, others)
	}
	var values [][]string
	for _, s := range p.Steps {
		for _, v := range s.Values {
			values = append(values, []string{s.Name, v.Name, v.Value})
		}
	}
	if len(values) > 0 {
		b.line("%s Values read\n", h)
		b.table([]string{"Step", "Expression", "Value"}, values)
	}
	if p.Returned != "" || p.Err != "" {
		b.line("%s Returned\n", h)
		b.fence("text", strings.Trim(p.Returned+"\n"+map[bool]string{true: "error: " + p.Err}[p.Err != "" && !strings.Contains(p.Returned, p.Err)], "\n"))
	}
	if len(p.Log) > 0 {
		b.line("%s Operator log during this pass\n", h)
		b.fence("text", opdLogBlock(p.Log))
	}
}

func opdLogBlock(l []opdLogLine) string {
	var s strings.Builder
	for _, x := range l {
		if x.Raw != "" {
			s.WriteString(x.Raw + "\n")
			continue
		}
		fmt.Fprintf(&s, "%s %s %s", time.UnixMilli(x.At).UTC().Format("2006-01-02T15:04:05.000Z"), strings.ToUpper(x.Level), x.Msg)
		if x.Err != "" {
			s.WriteString(" error: " + x.Err)
		}
		s.WriteString("\n")
	}
	return s.String()
}

func opdIsWrite(c opdCall) bool {
	return c.Group == "api" && c.Verb != "Get" && c.Verb != "List"
}

// opdCallText is a call in words: "Update StatefulSet pxc/cluster1-pxc", "Exec on cluster1-pxc-0: SELECT 1".
func opdCallText(c opdCall) string {
	name := c.Name
	if c.NS != "" && name != "" {
		name = c.NS + "/" + name
	}
	s := strings.Join(strings.Fields(c.Verb+" "+c.Kind+" "+name), " ")
	if c.Host != "" {
		s += " on " + c.Host
	}
	if c.Text != "" {
		s += ": " + k8sCLIText(c.Text, 300)
	}
	return s
}

func opdDiffAsText(l []opdDiffLine) string {
	var s strings.Builder
	for _, d := range l {
		if d.Op == "@" {
			s.WriteString("@@ " + d.Text + "\n")
			continue
		}
		text := d.Text
		if len(text) > 400 { // a whole object kept in an annotation
			text = fmt.Sprintf("%s … (%d characters)", opdCut(text, 160), len(text))
		}
		s.WriteString(firstNonEmpty(d.Op, " ") + text + "\n")
	}
	return s.String()
}

// opdWaterfallRows are the steps of a pass with their calls under them, in the order they began.
func opdWaterfallRows(p *opdPass) [][]string {
	type row struct {
		start, dur int64
		depth      int
		what, err  string
		call       bool
		changed    bool // a write that did something
	}
	depth := map[string]int{}
	var all []row
	for _, s := range p.Steps {
		all = append(all, row{start: s.StartUS, dur: s.DurUS, depth: s.Depth, what: firstNonEmpty(s.Name, s.Func), err: s.Err})
		if _, ok := depth[s.Step]; !ok {
			depth[s.Step] = s.Depth + 1
		}
	}
	for _, c := range p.Calls {
		all = append(all, row{start: c.StartUS, dur: c.DurUS, depth: depth[c.Step], what: opdCallText(c), err: c.Err, call: true, changed: opdIsWrite(c) && !c.Noop})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].start != all[j].start {
			return all[i].start < all[j].start
		}
		return !all[i].call && all[j].call
	})
	var out [][]string
	small, sum := 0, int64(0)
	for i, r := range all {
		// In a long pass the many that took next to nothing hide the few that count.
		if len(all) > 30 && p.DurMs > 0 && r.dur >= 0 && float64(r.dur)/10/p.DurMs < 0.5 && r.err == "" && !r.changed {
			small++
			sum += r.dur
			continue
		}
		if len(out) == 300 {
			out = append(out, []string{"", "", "", fmt.Sprintf("and %d more", len(all)-i), ""})
			break
		}
		share := ""
		if p.DurMs > 0 && r.dur >= 0 {
			share = fmt.Sprintf("%.0f %%", float64(r.dur)/10/p.DurMs)
		}
		took := opdUS(r.dur)
		out = append(out, []string{opdUS(r.start), took, share, strings.Repeat("\u00a0\u00a0\u00a0", r.depth) + r.what, r.err})
	}
	if small > 0 {
		out = append(out, []string{"", opdUS(sum), "", fmt.Sprintf("%d more, each under half a percent of the pass", small), ""})
	}
	return out
}

// ---------------------------------------------------------------- a stop

func opdStopReport(s *opdStop, of opdReportOf, by []opdByHand) string {
	var b opdMD
	b.line("# Stop %d of the operator, %s\n", s.N, opdMDText(opdStopPlace(s)))
	b.stopBody(s, of, "##")
	for _, h := range by {
		b.byHand(h, "##")
	}
	b.end(of)
	return b.String()
}

func opdStopLong(s *opdStop) string {
	if s.Until <= 0 {
		return "it is still stopped"
	}
	return opdDur(time.Duration(s.Until-s.At) * time.Millisecond)
}

func (b *opdMD) stopBody(s *opdStop, of opdReportOf, h string) {
	why := map[string]string{"marker": "a marker was reached", "step": "a step ended", "pause": "somebody pressed Pause", "panic": "the operator panicked",
		"watch": "a value was written", "snapshot": "a snapshot was taken"}[s.Reason]
	why = firstNonEmpty(why, s.Reason)
	if s.Detail != "" {
		why = strings.TrimPrefix(why+": "+s.Detail, ": ")
	}
	b.facts([2]string{"Cluster", of.Label}, [2]string{"Operator", of.operator()}, [2]string{"Stopped at", opdWhen(s.At)}, [2]string{"For", opdStopLong(s)},
		[2]string{"Because", why}, [2]string{"By", s.By}, [2]string{"Goroutine", fmt.Sprint(s.Goroutine)}, [2]string{"On the page", of.Link})
	if p := s.Pass; p != nil {
		b.line("%s This pass\n", h)
		gen := ""
		if p.Generation > 0 {
			gen = fmt.Sprintf("%d, the operator has seen %d", p.Generation, p.Observed)
		}
		n := ""
		if p.N > 0 {
			n = fmt.Sprintf("number %d of this session", p.N)
		}
		b.facts([2]string{"Object", strings.TrimSpace(p.Kind + " " + p.Object)}, [2]string{"Controller", p.Controller}, [2]string{"Why it ran", opdWhyText(p.Why)},
			[2]string{"Pass", n}, [2]string{"Began", opdWhen(p.Start)}, [2]string{"Generation", gen}, [2]string{"State", p.State}, [2]string{"Step", p.Here})
		if len(p.Steps) > 0 {
			b.table([]string{"From the start", "Took", "Share", "What", "Error"}, opdWaterfallRows(&opdPass{Steps: p.Steps}))
		}
	}
	if len(s.Frames) > 0 {
		b.line("%s Stack\n", h)
		var t strings.Builder
		for _, f := range s.Frames {
			fmt.Fprintf(&t, "%2d  %s\n      %s\n", f.I, f.Name, opdCodePlace(f.File, f.Line))
		}
		if s.Cut {
			t.WriteString("    (there are more frames than were read)\n")
		}
		b.fence("text", t.String())
	}
	for _, v := range []struct {
		title string
		l     []opdValue
	}{{"Returned", s.Returned}, {"Watched expressions", s.Watches}, {"Values that were open", s.Values}} {
		if len(v.l) > 0 {
			b.line("%s %s\n", h, v.title)
			var t strings.Builder
			opdValueText(&t, v.l, 0)
			b.fence("text", t.String())
		}
	}
	if len(s.Since) > 0 {
		b.line("%s Read and written since the stop before\n", h)
		var rows [][]string
		for _, c := range s.Since {
			rows = append(rows, []string{opdCallText(c), opdUS(c.DurUS), firstNonEmpty(c.Err, map[bool]string{true: "changed nothing"}[c.Noop])})
		}
		b.table([]string{"Call", "Took", "Result"}, rows)
		for _, c := range s.Since {
			if len(c.Diff) > 0 {
				b.line("%s, what was there against what was sent:\n", opdMDText(opdCallText(c)))
				b.fence("diff", opdDiffAsText(c.Diff))
			}
		}
	}
}

func opdValueText(b *strings.Builder, l []opdValue, depth int) {
	in := strings.Repeat("  ", depth)
	for _, v := range l {
		text := v.Text
		if v.Nil && text == "" {
			text = "nil"
		}
		fmt.Fprintf(b, "%s%s = %s", in, firstNonEmpty(v.Name, v.Expr), strings.ReplaceAll(text, "\n", "\n"+in+"  "))
		if v.Changed {
			b.WriteString("   (changed")
			if v.Was != "" {
				b.WriteString(", was " + opdOneLine(v.Was))
			}
			b.WriteString(")")
		}
		if v.Edited != "" {
			b.WriteString("   (edited here, was " + opdOneLine(v.Edited) + ")")
		}
		b.WriteString("\n")
		for _, r := range v.Rows {
			b.WriteString(in + "  " + strings.Join(r, "  ") + "\n")
		}
		opdValueText(b, v.Kids, depth+1)
		if v.More > 0 {
			fmt.Fprintf(b, "%s  (%d more)\n", in, v.More)
		}
	}
}

// ---------------------------------------------------------------- a snapshot

func opdSnapshotReport(s *opdSnapshot, of opdReportOf) string {
	var b opdMD
	b.line("# Where the operator was, %s\n", opdWhen(s.At))
	b.snapshotBody(s, of, "##")
	b.end(of)
	return b.String()
}

func (b *opdMD) snapshotBody(s *opdSnapshot, of opdReportOf, h string) {
	b.facts([2]string{"Cluster", of.Label}, [2]string{"Operator", of.operator()}, [2]string{"Taken", opdWhen(s.At)}, [2]string{"Paused for", opdUS(s.PausedUS)},
		[2]string{"Goroutines", fmt.Sprint(s.Total)}, [2]string{"Taken by itself because", s.Why}, [2]string{"By", s.By}, [2]string{"On the page", of.Link})
	if s.Verdict != "" {
		b.line("%s What it was waiting for\n\n%s\n", h, opdMDText(s.Verdict))
	}
	var rows [][]string
	var stacks strings.Builder
	n := 0
	for _, g := range s.Groups {
		if g.Folded {
			rows = append(rows, []string{g.Label, fmt.Sprint(g.Total), "", "", ""})
			continue
		}
		for _, r := range g.Rows {
			since := ""
			if r.SinceMs >= 0 {
				since = opdDur(time.Duration(r.SinceMs) * time.Millisecond)
			}
			name := r.Name
			if r.Object != "" {
				name += ", " + r.Object
			}
			if r.Stuck {
				name += " (stuck: the same in the snapshot before)"
			}
			rows = append(rows, []string{g.Label, fmt.Sprint(max(r.Count, 1)), name, firstNonEmpty(r.Wait.Text, r.Wait.Kind), since})
			if len(r.Frames) == 0 || n >= 40 {
				continue
			}
			n++
			fmt.Fprintf(&stacks, "goroutine %d: %s, waits for %s\n", r.ID, name, firstNonEmpty(r.Wait.Text, r.Wait.Kind))
			for i, f := range r.Frames {
				if i == 12 {
					fmt.Fprintf(&stacks, "    and %d frames more\n", len(r.Frames)-i)
					break
				}
				fmt.Fprintf(&stacks, "    %s  %s\n", f.Name, opdCodePlace(f.File, f.Line))
			}
			stacks.WriteString("\n")
		}
	}
	if len(rows) > 0 {
		b.line("%s Goroutines\n", h)
		b.table([]string{"Group", "Count", "Which", "Waits for", "Since"}, rows)
	}
	if len(s.Edges) > 0 {
		b.line("%s Who waits on whom\n", h)
		for _, e := range s.Edges {
			b.line("- goroutine %d waits for %s: %s", e.From, opdMDText(e.To), opdMDText(e.Text))
		}
		b.line("")
	}
	if stacks.Len() > 0 {
		b.line("%s Stacks\n", h)
		b.fence("text", stacks.String())
	}
	if len(s.Next) > 0 {
		b.line("%s What to do next\n", h)
		for _, x := range s.Next {
			t := opdMDText(x.Label)
			if x.Text != "" {
				t += ": " + opdMDText(x.Text)
			}
			if x.ID == "kubectl" && x.Arg != "" {
				t += " `" + x.Arg + "`"
			}
			b.line("- %s", t)
		}
		b.line("")
	}
}

// ---------------------------------------------------------------- a session

// opdSessionView is a session as its report needs it. Passes, stops and snapshots come from what
// was kept (opdkeep.go); the rest is the session's own.
type opdSessionView struct {
	Target    k3dDebugTarget
	Since     int64 // ms, when it began
	Markers   []opdMarker
	Places    bool // Markers are only the places its passes went through: for the script by hand
	Log       []opdLine
	StoppedMs int64
	PausedUS  int64
	Passes    []*opdPass // in full, newest first
	Stops     []*opdStop
	Snapshots []*opdSnapshot
}

const (
	opdReportPasses = 100 // rows
	opdReportFull   = 10  // passes written out
)

func opdSessionReport(v opdSessionView, of opdReportOf) string {
	var b opdMD
	b.line("# Operator debugger session\n")
	count := func(n int, one, many string) string {
		if n == 0 {
			return ""
		}
		return fmt.Sprintf("%d %s", n, plural(n, one, many))
	}
	held := strings.Trim(strings.Join([]string{count(len(v.Passes), "pass", "passes"), count(len(v.Stops), "stop", "stops"), count(len(v.Snapshots), "snapshot", "snapshots")}, ", "), ", ")
	held = strings.ReplaceAll(held, ", , ", ", ")
	stopped, paused := "", ""
	if v.StoppedMs > 0 {
		stopped = opdDur(time.Duration(v.StoppedMs)*time.Millisecond) + " in total. The operator managed nothing in that time"
	}
	if v.PausedUS > 0 {
		paused = opdUS(v.PausedUS) + " in total"
	}
	b.facts([2]string{"Cluster", of.Label}, [2]string{"Operator", of.operator()}, [2]string{"Since", opdWhen(v.Since)}, [2]string{"Holds", firstNonEmpty(held, "nothing yet")},
		[2]string{"Stopped", stopped}, [2]string{"Paused by trace markers", paused}, [2]string{"On the page", of.Link})
	if len(v.Passes) > 0 {
		b.line("## Passes\n")
		var rows [][]string
		for i, p := range v.Passes {
			if i == opdReportPasses {
				rows = append(rows, []string{"", fmt.Sprintf("and %d more", len(v.Passes)-i), "", "", "", ""})
				break
			}
			rows = append(rows, []string{opdClock(p.Start), p.Controller, p.Object, firstNonEmpty(p.Why.Text, "not known"), opdMS(p.DurMs), p.Did})
		}
		b.table([]string{"UTC", "Controller", "Object", "Why it ran", "Took", "Did"}, rows)
	}
	for _, s := range v.Snapshots {
		b.line("## Snapshot at %s UTC\n", opdClock(s.At))
		b.snapshotBody(s, opdReportOf{}, "###")
	}
	stacks := map[string]int{}
	for _, s := range v.Stops {
		b.line("## Stop %d %s\n", s.N, opdMDText(opdStopPlace(s)))
		key := ""
		for _, f := range s.Frames {
			key += fmt.Sprintf("%s %s:%d\n", f.Name, f.File, f.Line)
		}
		if n := stacks[key]; n > 0 {
			one := *s
			one.Frames = nil
			b.stopBody(&one, opdReportOf{}, "###")
			b.line("The stack is the one of stop %d.\n", n)
			continue
		}
		stacks[key] = s.N
		b.stopBody(s, opdReportOf{}, "###")
	}
	full, left := 0, 0
	for _, p := range v.Passes {
		if p.Class == "quiet" {
			continue
		}
		if full == opdReportFull {
			left++
			continue
		}
		full++
		b.line("## Pass at %s UTC over %s\n", opdClock(p.Start), opdMDText(p.Object))
		b.passBody(p, opdReportOf{}, "###")
	}
	if left > 0 {
		b.line("%d more passes changed something or failed. Each has a report of its own.\n", left)
	}
	if len(v.Markers) > 0 && !v.Places {
		b.line("## Markers\n")
		var rows [][]string
		for _, m := range v.Markers {
			state := fmt.Sprintf("%d %s", m.Hits, plural(int(m.Hits), "hit", "hits"))
			switch {
			case m.Off:
				state = "off"
			case !m.Verified:
				state = "not armed: " + firstNonEmpty(m.Message, "no reason given")
			}
			rows = append(rows, []string{opdMarkerSays(m), state})
		}
		b.table([]string{"Marker", "State"}, rows)
	}
	if len(v.Log) > 0 {
		b.line("## Session log\n")
		var t strings.Builder
		for _, l := range v.Log {
			by := ""
			if l.By != "" {
				by = l.By + ": "
			}
			fmt.Fprintf(&t, "%s  %-6s %s%s\n", opdClock(l.At), l.Kind, by, k8sMaskLine(l.Text))
		}
		b.fence("text", t.String())
	}
	for _, h := range opdByHandFor(v.Target, v.Markers) {
		b.byHand(h, "##")
	}
	b.end(of)
	return b.String()
}
