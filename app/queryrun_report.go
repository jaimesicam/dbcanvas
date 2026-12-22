package main

// Query Runner — the Markdown report of a run: what was set up, what each card did
// second by second, its figures and errors, what was expected against what was seen,
// and what was left running. Built from the same view the page reads, so a live run, a
// saved one and a range of either report the same way.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// handleQueryRunReport is GET /api/queryrun/runs/{id}/report.md?from=&to= (ms from the
// run's start).
func (a *App) handleQueryRunReport(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var v qrRunView
	if run := qrGet(r.PathValue("id")); run != nil {
		v = run.snapshot(0, true)
	} else if raw := a.qrSaved(r.PathValue("id")); raw != nil {
		if err := json.Unmarshal(raw, &v); err != nil {
			writeErr(w, http.StatusInternalServerError, "the saved run does not read: "+err.Error())
			return
		}
	} else {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	fromMs, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	toMs := int64(-1)
	if s := r.URL.Query().Get("to"); s != "" {
		toMs, _ = strconv.ParseInt(s, 10, 64)
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="query-run-%s.md"`, v.ID))
	w.Write([]byte(qrReportMarkdown(v, fromMs, toMs)))
}

// qrReportMarkdown renders a run, or the range [fromMs, toMs] of it (toMs < 0: to the end).
func qrReportMarkdown(v qrRunView, fromMs, toMs int64) string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	title := v.Scenario
	if title == "" {
		title = "Query run " + v.ID
	}
	p("# %s\n\n", title)
	outcome := v.Outcome
	if outcome == "" {
		outcome = v.Status
	}
	if v.Phase != "" && v.Phase != "finished" {
		outcome = v.Phase
	}
	start, _ := time.Parse(time.RFC3339Nano, v.Start)
	line := []string{"Outcome: **" + outcome + "**"}
	if !start.IsZero() {
		line = append(line, "started "+start.Local().Format("2 Jan 2006 15:04:05"))
	}
	line = append(line, fmt.Sprintf("duration %s", qrFmtMs(v.NowMs)))
	p("%s\n\n", strings.Join(line, " · "))
	fromS, toS := int(fromMs/1000), -1
	if toMs >= 0 {
		toS = int(toMs / 1000)
		p("Range: %s to %s.\n\n", qrFmtMs(fromMs), qrFmtMs(toMs))
	}
	if v.Message != "" {
		p("> %s\n\n", v.Message)
	}
	if v.Spec != nil && strings.TrimSpace(v.Spec.Note) != "" {
		p("%s\n\n", strings.TrimSpace(v.Spec.Note))
	}

	// Setup: the cards as they were run.
	p("## Cards\n\n")
	specs := map[string]qrCardSpec{}
	if v.Spec != nil {
		for _, c := range v.Spec.Cards {
			specs[c.ID] = c
		}
	}
	for _, c := range v.Cards {
		s := specs[c.ID]
		where := c.Server
		if c.StackName != "" {
			where += " (" + c.StackName + ")"
		}
		if c.Database != "" {
			where += ", database " + c.Database
		}
		if c.Account != "" {
			where += ", as " + c.Account
		}
		p("### %s\n\n", c.Label)
		p("%s · %d session(s) · %s\n\n", strings.TrimSpace(where), c.Threads, qrRuleSentence(s, v.Cards))
		for _, part := range []struct{ name, sql string }{{"Setup", s.SetupSQL}, {"Body", c.SQL}, {"Teardown", s.TeardownSQL}} {
			if strings.TrimSpace(part.sql) == "" {
				continue
			}
			p("%s:\n\n```sql\n%s\n```\n\n", part.name, strings.TrimSpace(part.sql))
		}
	}
	if v.Spec != nil && strings.TrimSpace(v.Spec.CleanupSQL) != "" {
		p("Cleanup:\n\n```sql\n%s\n```\n\n", strings.TrimSpace(v.Spec.CleanupSQL))
	}

	// Timeline as lanes, one column per second (or per few seconds on a long run).
	last := 0
	for _, c := range v.Cards {
		if n := len(c.Seconds); n > 0 && c.Seconds[n-1].T > last {
			last = c.Seconds[n-1].T
		}
	}
	if toS >= 0 && toS < last {
		last = toS
	}
	if last >= fromS {
		span := last - fromS + 1
		step := 1
		for span/step > 60 {
			step++
		}
		p("## Timeline\n\n")
		p("One column is %d s. `█` running, `▒` waiting on the server (a lock), `·` waiting to start, `░` gated, `x` an error in that second, `c` cut, blank: not running.\n\n```\n", step)
		width := 0
		for _, c := range v.Cards {
			if len(c.Label) > width {
				width = len(c.Label)
			}
		}
		if width > 20 {
			width = 20
		}
		cols := (last-fromS)/step + 1
		ax := []rune(strings.Repeat(" ", cols+8))
		for c := 0; c < cols; c++ {
			t := fromS + c*step
			if t%(step*10) != 0 {
				continue
			}
			lbl := []rune(fmt.Sprintf("%ds", t))
			free := true
			for k := range lbl {
				if c+k >= len(ax) || ax[c+k] != ' ' || (c > 0 && ax[c-1] != ' ') {
					free = false
				}
			}
			if free {
				copy(ax[c:], lbl)
			}
		}
		axis := strings.Repeat(" ", width+2) + string(ax)
		p("%s\n", strings.TrimRight(axis, " "))
		for _, c := range v.Cards {
			bySec := map[int]qrSecond{}
			for _, s := range c.Seconds {
				bySec[s.T] = s
			}
			row := []rune{}
			for t := fromS; t <= last; t += step {
				ch := ' '
				for k := t; k < t+step && k <= last; k++ {
					s, ok := bySec[k]
					if !ok {
						continue
					}
					switch {
					case s.Failed > 0:
						ch = 'x'
					case s.Cut > 0 && ch != 'x':
						ch = 'c'
					case s.Blocked > 0 && s.Running == 0 && s.Completed == 0 && ch != 'x' && ch != 'c' && ch != '█':
						ch = '▒'
					case (s.Running > 0 || s.Started > 0 || s.Completed > 0) && ch != 'x' && ch != 'c':
						ch = '█'
					case s.Gated > 0 && ch == ' ':
						ch = '░'
					case s.Waiting > 0 && ch == ' ':
						ch = '·'
					}
				}
				row = append(row, ch)
			}
			lbl := c.Label
			if len(lbl) > width {
				lbl = lbl[:width]
			}
			p("%-*s  %s\n", width, lbl, strings.TrimRight(string(row), " "))
		}
		p("```\n\n")

		// Per second, the figures behind the lanes (at most 120 rows).
		p("## Per second\n\n| s | card | started | completed | failed | cut | p95 ms | max ms |\n|---:|---|---:|---:|---:|---:|---:|---:|\n")
		rows := 0
		for t := fromS; t <= last && rows < 120; t++ {
			for _, c := range v.Cards {
				for _, s := range c.Seconds {
					if s.T != t || (s.Started+s.Completed+s.Failed+s.Cut) == 0 {
						continue
					}
					p("| %d | %s | %d | %d | %d | %d | %s | %s |\n", t, c.Label, s.Started, s.Completed, s.Failed, s.Cut, qrFmtF(s.P95), qrFmtF(s.MaxMs))
					rows++
				}
			}
		}
		if rows == 0 {
			p("| | nothing ran in this range | | | | | | |\n")
		}
		p("\n")
	}

	// Figures.
	p("## Figures\n\n| card | status | completed | failed | cut | rate /s | p50 ms | p95 ms | p99 ms | max ms | gated |\n|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, c := range v.Cards {
		t := c.Totals
		if fromMs > 0 || toMs >= 0 {
			t = qrSumSeconds(c.Seconds, fromS, toS)
		}
		status := c.Status
		if c.Why != "" {
			status += " (" + c.Why + ")"
		}
		p("| %s | %s | %d | %d | %d | %s | %s | %s | %s | %s | %s |\n", c.Label, qrMDCell(status), t.Completed, t.Failed, t.Cut,
			qrFmtF(t.RatePerS), qrFmtF(t.P50), qrFmtF(t.P95), qrFmtF(t.P99), qrFmtF(t.MaxMs), qrFmtMs(t.GatedMs))
	}
	p("\n")

	// Errors by class.
	var errs []string
	for _, c := range v.Cards {
		for _, e := range c.Errors {
			code := ""
			if e.Code != "" {
				code = " " + e.Code
			}
			errs = append(errs, fmt.Sprintf("- **%s**, %s%s: %d, first at %s, last at %s. `%s`",
				c.Label, e.Class, code, e.Count, qrFmtMs(e.FirstMs), qrFmtMs(e.LastMs), qrMDCell(qrClip(e.Message, 300))))
		}
	}
	if len(errs) > 0 {
		p("## Errors\n\n%s\n\n", strings.Join(errs, "\n"))
	}

	// Expected vs seen.
	if len(v.Expect) > 0 {
		p("## Expected vs seen\n\n| | expected | seen | note |\n|---|---|---|---|\n")
		for _, e := range v.Expect {
			mark := "✗"
			if e.Pass {
				mark = "✓"
			}
			seen := qrFmtF(e.Seen)
			if e.Text != "" {
				seen = e.Text
			}
			p("| %s | %s | %s | %s |\n", mark, qrMDCell(e.Line), qrMDCell(seen), qrMDCell(e.Note))
		}
		p("\n")
	}

	// Left running, and notes.
	var left []string
	for _, c := range v.Cards {
		for _, l := range c.Left {
			state := "still running when the run ended"
			if l.Ended {
				state = "ended later"
			}
			left = append(left, fmt.Sprintf("- %s, session %d: `%s` on %s (id %d), %s", c.Label, l.Session, qrMDCell(l.SQL), l.Server, l.ServerID, state))
		}
	}
	if len(left) > 0 {
		p("## Left running\n\n%s\n\n", strings.Join(left, "\n"))
	}
	var notes []string
	for _, c := range v.Cards {
		for _, n := range c.Notes {
			notes = append(notes, "- "+c.Label+": "+n)
		}
	}
	if v.Note != "" {
		notes = append(notes, "- "+v.Note)
	}
	for _, w := range v.Warnings {
		notes = append(notes, "- "+w.Message)
	}
	if len(notes) > 0 {
		p("## Notes\n\n%s\n\n", strings.Join(notes, "\n"))
	}
	return b.String()
}

// qrRuleSentence says when a card started and stopped, in words.
func qrRuleSentence(s qrCardSpec, cards []qrCardView) string {
	label := func(id string) string {
		for _, c := range cards {
			if c.ID == id {
				return c.Label
			}
		}
		return id
	}
	var parts []string
	switch s.Start.Kind {
	case "delay":
		parts = append(parts, fmt.Sprintf("starts %s after the run", qrFmtMs(int64(s.Start.DelayMs))))
	case "card":
		switch s.Start.Event {
		case "starts":
			parts = append(parts, "starts when "+label(s.Start.Card)+" starts")
		case "finishes":
			parts = append(parts, "starts when "+label(s.Start.Card)+" finishes")
		default:
			parts = append(parts, fmt.Sprintf("starts when %s has run %s", label(s.Start.Card), qrFmtMs(int64(s.Start.MinRunningMs))))
		}
	case "gate":
		parts = append(parts, "starts when its run condition opens")
	default:
		parts = append(parts, "starts with the run")
	}
	if s.Gate.Enabled {
		what := "a statement matching `" + s.Gate.Pattern + "`"
		if s.Gate.On == "state" {
			what = "a session in state `" + s.Gate.Pattern + "`"
		}
		if s.Gate.On == "metric" && s.Gate.Metric != nil {
			parts = append(parts, fmt.Sprintf("runs while `%s` %s %g", s.Gate.Metric.SQL, s.Gate.Metric.Op, s.Gate.Metric.Value))
		} else if s.Gate.Condition == "no_match" {
			parts = append(parts, "runs while no "+strings.TrimPrefix(what, "a ")+" is running")
		} else {
			parts = append(parts, "runs while "+what+" is running")
		}
	}
	if s.Count > 0 {
		parts = append(parts, fmt.Sprintf("%d run(s)", s.Count))
	}
	if s.TimeLimitS > 0 {
		parts = append(parts, fmt.Sprintf("time limit %d s", s.TimeLimitS))
	}
	var stops []string
	if s.Stop.GateCloses {
		stops = append(stops, "its run condition closes")
	}
	if s.Stop.AfterCard != "" {
		stops = append(stops, label(s.Stop.AfterCard)+" finishes")
	}
	if s.Stop.OnError {
		stops = append(stops, "the first error")
	}
	if s.Stop.ErrorPct > 0 {
		stops = append(stops, fmt.Sprintf("errors pass %d %%", s.Stop.ErrorPct))
	}
	if len(stops) > 0 {
		parts = append(parts, "stops when "+strings.Join(stops, " or "))
	}
	if s.Txn.Mode == "iteration" {
		t := "one transaction per run"
		if s.Txn.Isolation != "" {
			t += ", " + strings.ToLower(s.Txn.Isolation)
		}
		parts = append(parts, t)
	}
	if s.LeaveRunning {
		parts = append(parts, "leaves a cut statement running")
	}
	return strings.Join(parts, ", ")
}

func qrFmtMs(ms int64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%d ms", ms)
	case ms < 60000:
		return strconv.FormatFloat(float64(ms)/1000, 'f', 1, 64) + " s"
	}
	return fmt.Sprintf("%dm%02ds", ms/60000, (ms%60000)/1000)
}

func qrFmtF(f float64) string {
	if f == 0 {
		return "0"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func qrMDCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

// qrExpectSummary counts passed and failed expectations, for the CLI's exit status.
func qrExpectSummary(ex []qrExpectResult) (pass, fail int) {
	for _, e := range ex {
		if e.Pass {
			pass++
		} else {
			fail++
		}
	}
	return
}
