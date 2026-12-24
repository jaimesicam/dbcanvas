package main

// logsummary_hang.go — InnoDB's long semaphore waits, and the end it makes of a hung server.
//
// A thread that has waited more than 240 s for a mutex or an RW-latch is reported ("A long
// semaphore wait:"), and again about every 30 s for as long as it waits, each time with the
// place it waits at, the latch and, when the latch knows it, the thread that holds it. When
// one wait passes the limit (600 s by default) InnoDB takes the server as hung and aborts it:
// a [FATAL] record that says so, its own assertion (ib::fatal), and the crash handler's block
// for signal 6. The four are one end, and it is not a crash of the code in the stack trace:
// that trace is the monitor thread that gave up.
//
// The wording is the same from MySQL 5.7 to 8.4; 5.7 writes no MY-nnnnnn code, so the text is
// what is matched. The reports name latches, never why the holder kept one, so the finding
// gives what the log does record beside them (an fsync that never returned) and where to look.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	lsLabelLongWait  = "Long semaphore wait"
	lsLabelHangEnd   = "InnoDB ended the server after a hang"
	lsLabelHangAbort = "InnoDB aborted on purpose (ib::fatal)"
)

var lsHangRules = []lsRule{
	{substr: []string{"A long semaphore wait:"},
		class: lsClassStorage, sev: lsSevWarn, label: lsLabelLongWait,
		means: "An InnoDB thread has waited more than 240 seconds for a mutex or a latch inside the server. It is reported again about every 30 seconds while the wait lasts, and one that passes the limit (600 seconds by default) makes InnoDB end the server. " +
			"The record names the latch and often its holder, not why the holder keeps it.",
		enrich: func(r lsRecord, e *lsEvent) {
			if w := lsReadWait(r); w != nil {
				e.Message = fmt.Sprintf("thread %s had waited %d s at %s for %s", w.thread, w.secs, w.at, w.latchText())
			}
		}},
	{substr: []string{"We intentionally crash the server because it appears to be hung"},
		class: lsClassCrash, sev: lsSevBad, label: lsLabelHangEnd,
		means: "One thread had waited for a latch longer than InnoDB's limit, so InnoDB took the server as hung and ended it itself. The assertion and the signal 6 that follow are how it does that.",
		enrich: func(_ lsRecord, e *lsEvent) {
			e.State, e.hang = lsStateDown, true
		}},
}

// lsWait is one "A long semaphore wait:" record.
type lsWait struct {
	ts     float64
	thread string
	at     string // file:line it waits at
	secs   int    // how long it had waited by then
	lock   string // X-lock, SX-lock, S-lock; empty for a mutex
	latch  string // the mutex's name, or where the RW-latch was created
	holder string // the thread that holds it, when the record says
	mode   string // the mode it is held in
	lastX  string // where the RW-latch was last write-locked
}

func (w *lsWait) latchText() string {
	s := "the mutex " + w.latch
	if w.lock != "" {
		s = "an " + w.lock + " on the RW-latch created at " + w.latch
	}
	if w.latch == "" {
		s = "a latch the record does not name"
	}
	if w.holder != "" {
		s += ", held by thread " + w.holder
		if w.mode != "" {
			s += " in mode " + w.mode
		}
	}
	if w.lastX != "" {
		s += ", last write-locked at " + w.lastX
	}
	return s
}

var (
	lsWaitHead   = regexp.MustCompile(`^--Thread (\S+) has waited at (\S+) line (\d+) for (\d+)(?:\.\d+)?\s+seconds the semaphore`)
	lsWaitMutex  = regexp.MustCompile(`^Mutex at \S+, (?:Mutex )?(\S+) created `)
	lsWaitLocker = regexp.MustCompile(`, locked by (\w+)`)
	lsWaitRW     = regexp.MustCompile(`^(\S+-lock)(?: \(wait_ex\))? on RW-latch at \S+ created in file (\S+) line (\d+)`)
	lsWaitWriter = regexp.MustCompile(`^a writer \(thread id (\S+)\) has reserved it in mode\s+(.+)$`)
	lsWaitReader = regexp.MustCompile(`^number of readers 1 \(thread id (\S+)\)`)
	lsWaitLastX  = regexp.MustCompile(`^Last time write locked in file (\S+) line (\d+)`)
	lsPendFsync  = regexp.MustCompile(`^Pending flushes \(fsync\) log: (\d+); buffer pool: (\d+)`)
	lsOSFsyncs   = regexp.MustCompile(`, (\d+) OS fsyncs`)
	lsHangLimit  = regexp.MustCompile(`has lasted > (\d+) seconds`)
	lsCoreLine   = regexp.MustCompile(`(?m)^Writing a core file`)
)

// lsReadWait reads the wait at the head of the record's body. What follows it there is the
// InnoDB monitor's output, which lists every waiting thread again: only the first is this
// record's own.
func lsReadWait(r lsRecord) *lsWait {
	var w *lsWait
	for _, l := range r.Body {
		if m := lsWaitHead.FindStringSubmatch(l); m != nil {
			if w != nil {
				break
			}
			n, _ := strconv.Atoi(m[4])
			w = &lsWait{ts: r.TS, thread: m[1], at: m[2] + ":" + m[3], secs: n}
			continue
		}
		if w == nil {
			continue
		}
		if l == "" || strings.HasPrefix(l, "InnoDB:") {
			break
		}
		if m := lsWaitMutex.FindStringSubmatch(l); m != nil {
			w.latch = m[1]
			if h := lsWaitLocker.FindStringSubmatch(l); h != nil {
				w.holder = h[1]
			}
		} else if m := lsWaitRW.FindStringSubmatch(l); m != nil {
			w.lock, w.latch = m[1], m[2]+":"+m[3]
		} else if m := lsWaitWriter.FindStringSubmatch(l); m != nil {
			w.holder, w.mode = m[1], strings.TrimSpace(m[2])
		} else if m := lsWaitReader.FindStringSubmatch(l); m != nil && w.holder == "" {
			w.holder, w.mode = m[1], "shared"
		} else if m := lsWaitLastX.FindStringSubmatch(l); m != nil {
			w.lastX = m[1] + ":" + m[2]
		}
	}
	return w
}

// lsHang is one stretch of long waits in one source.
type lsHang struct {
	first, last float64
	waits       []lsWait
	reports     int // records, whether or not their body could be read
	// What the InnoDB monitor output between the reports says about I/O.
	monitors, logFsync, poolFsync int // outputs, and those with an fsync outstanding
	fsyncLo, fsyncHi              int // the fsync counter's range
	ended                         float64
	limit                         string // seconds, from the [FATAL] record
	core                          bool
	resumed                       bool // the server wrote records of its own after the last report
}

// began is when the oldest wait started: a report's time less the seconds it had lasted.
func (h *lsHang) began() float64 {
	at := h.first
	for _, w := range h.waits {
		if t := w.ts - float64(w.secs); t < at {
			at = t
		}
	}
	return at
}

func (h *lsHang) longest() int {
	n := 0
	for _, w := range h.waits {
		if w.secs > n {
			n = w.secs
		}
	}
	return n
}

// lsHangGap is how long after a report the next one still belongs to the same stretch: they
// come about 30 s apart, and later only when the server itself is stalled.
const lsHangGap = 180.0

// lsReadHangs gathers the long waits of one log, before their records are folded into one row.
func lsReadHangs(recs []lsRecord, offset float64) []lsHang {
	var out []lsHang
	var cur *lsHang
	for _, r := range recs {
		ts := r.TS + offset
		switch {
		case strings.Contains(r.Text, "A long semaphore wait:"):
			if cur == nil || cur.ended > 0 || ts-cur.last > lsHangGap {
				out = append(out, lsHang{first: ts})
				cur = &out[len(out)-1]
			}
			cur.last, cur.resumed = ts, false
			cur.reports++
			if w := lsReadWait(r); w != nil {
				w.ts = ts
				cur.waits = append(cur.waits, *w)
			}
			for _, l := range r.Body {
				if m := lsPendFsync.FindStringSubmatch(l); m != nil {
					cur.monitors++
					if m[1] != "0" {
						cur.logFsync++
					}
					if m[2] != "0" {
						cur.poolFsync++
					}
				} else if m := lsOSFsyncs.FindStringSubmatch(l); m != nil {
					n, _ := strconv.Atoi(m[1])
					if cur.fsyncLo == 0 || n < cur.fsyncLo {
						cur.fsyncLo = n
					}
					if n > cur.fsyncHi {
						cur.fsyncHi = n
					}
				}
			}
		case cur == nil:
		case strings.Contains(r.Text, "We intentionally crash the server because it appears to be hung"):
			cur.ended = ts
			if m := lsHangLimit.FindStringSubmatch(r.Text); m != nil {
				cur.limit = m[1]
			}
			cur.core = lsCoreLine.MatchString(r.bodyText())
		case cur.ended > 0 && ts-cur.ended < 60 && lsCoreLine.MatchString(r.bodyText()):
			cur.core = true
		case cur.ended == 0 && ts-cur.last > 60:
			cur.resumed = true
		}
	}
	return out
}

// lsTieHangEnd reads the assertion and the signal that follow InnoDB's own end as part of it.
func lsTieHangEnd(events []lsEvent) {
	at := -1.0
	for i := range events {
		e := &events[i]
		switch {
		case e.Label == lsLabelHangEnd:
			at = e.TS
		case at < 0 || e.TS-at > 60 || strings.HasPrefix(e.Label, "Server starting"):
			at = -1
		case e.Label == "Server crashed" && strings.Contains(e.Message, "ib::fatal"):
			e.hang, e.Label = true, lsLabelHangAbort
			e.Meaning = "How InnoDB ends the server on a [FATAL] error: it fails an assertion on purpose. The reason is the record before this one."
		case strings.HasPrefix(e.Label, "Server crashed"):
			e.hang = true
			e.Meaning = "The abort InnoDB raised itself when a semaphore wait passed its limit (the [FATAL] record before this). The backtrace is the monitor thread that gave up, not the thread the server was stuck behind."
			e.Message = strings.Replace(e.Message, "died in a background thread — no statement was running", "aborted from InnoDB's monitor thread", 1)
		}
	}
}

// lsRecordedCrash says whether an event is a crash the log itself recorded: InnoDB's own end, a
// failed assertion or the signal handler's block. A run that has one ended there.
func lsRecordedCrash(e lsEvent) bool {
	return e.Sev == lsSevBad && (e.hang || strings.HasPrefix(e.Label, "Server crashed"))
}

// lsThreads names threads in words: one by its id, more by their number.
func lsThreads(ids map[string]bool) string {
	if len(ids) == 1 {
		for id := range ids {
			return "Thread " + id
		}
	}
	return fmt.Sprintf("%d threads", len(ids))
}

// lsHangWaits says who waited where, for what and behind whom, the longest wait first.
func lsHangWaits(h *lsHang) string {
	type group struct {
		w       lsWait
		threads map[string]bool
		n, max  int
	}
	by, order, waiting := map[string]*group{}, []*group{}, map[string]bool{}
	for _, w := range h.waits {
		waiting[w.thread] = true
		k := w.at + "|" + w.lock + "|" + w.latch + "|" + w.holder
		g := by[k]
		if g == nil {
			g = &group{w: w, threads: map[string]bool{}}
			by[k] = g
			order = append(order, g)
		}
		g.threads[w.thread] = true
		g.n++
		if w.secs > g.max {
			g.max = w.secs
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].max > order[j].max })
	var parts []string
	var free, stuck []string
	told := map[string]bool{}
	for i, g := range order {
		if hd := g.w.holder; hd != "" && !told[hd] {
			told[hd] = true
			if waiting[hd] {
				stuck = append(stuck, hd)
			} else {
				free = append(free, hd)
			}
		}
		if i == 4 {
			parts = append(parts, fmt.Sprintf("%d more place(s) are in the records.", len(order)-4))
		}
		if i >= 4 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s waited at %s for %s (%s, up to %d s).", lsThreads(g.threads), g.w.at, g.w.latchText(), lsReports(g.n), g.max))
	}
	if len(stuck) > 0 {
		parts = append(parts, "Holding one latch and waiting for another: thread "+strings.Join(stuck, ", ")+".")
	}
	if len(free) > 0 {
		if len(free) == 1 {
			parts = append(parts, "Thread "+free[0]+" holds a latch and is not itself reported as waiting for one: what it was doing is not in these reports.")
		} else {
			parts = append(parts, "Threads "+strings.Join(free, ", ")+" hold a latch and are not themselves reported as waiting for one: what they were doing is not in these reports.")
		}
	}
	return strings.Join(parts, " ")
}

func lsReports(n int) string {
	if n == 1 {
		return "1 report"
	}
	return fmt.Sprintf("%d reports", n)
}

// lsHangIO is what the InnoDB monitor output says about I/O during the waits.
func lsHangIO(h *lsHang) string {
	in := func(n int) string {
		if n == h.monitors && n > 1 {
			return fmt.Sprintf("all %d", n)
		}
		return fmt.Sprintf("%d of %d", n, h.monitors)
	}
	var what []string
	if h.logFsync > 0 {
		what = append(what, "an fsync of the redo log was outstanding in "+in(h.logFsync))
	}
	if h.poolFsync > 0 {
		what = append(what, "an fsync of the data files was outstanding in "+in(h.poolFsync))
	}
	if len(what) == 0 {
		return ""
	}
	s := " In the InnoDB status outputs that come with the reports, " + strings.Join(what, " and ")
	if h.monitors > 1 && h.fsyncHi > 0 && h.fsyncLo == h.fsyncHi {
		s += fmt.Sprintf(", and the count of fsyncs stayed at %d from the first to the last", h.fsyncHi)
	}
	return s + "."
}

// lsFindingLongWaits reports each stretch of long semaphore waits.
func lsFindingLongWaits(b *lsBundle) []lsFinding {
	var out []lsFinding
	for _, s := range b.Sources {
		for i := range s.hangs {
			h := &s.hangs[i]
			node, began := lsNode(b, s.Idx), h.began()
			ev := lsPick(b, func(e lsEvent) bool {
				return e.Src == s.Idx && (e.Label == lsLabelLongWait && e.TS >= h.first-1 && e.TS <= h.last+1 ||
					h.ended > 0 && e.Label == lsLabelHangEnd && e.TS >= h.ended-1 && e.TS <= h.ended+1)
			})
			f := lsFinding{ID: "innodb-long-waits", Sev: lsSevWarn, Title: "InnoDB threads were stuck waiting for a latch",
				At: h.first, Until: h.last, Sources: []int{s.Idx}, Events: lsEventNos(ev, 8)}
			if n := h.longest(); n > 0 {
				f.Title = fmt.Sprintf("InnoDB threads waited up to %s for a latch", lsDur(float64(n)))
			}
			if h.reports == 1 {
				f.Detail = fmt.Sprintf("%s: 1 report of a long semaphore wait, at %s", node, lsClock(h.first))
			} else {
				f.Detail = fmt.Sprintf("%s: %d reports of a long semaphore wait, the first at %s and the last at %s", node, h.reports, lsClock(h.first), lsClock(h.last))
			}
			if n := h.longest(); n > 0 {
				f.Detail += fmt.Sprintf("; the oldest wait began about %s", lsClock(began))
			}
			f.Detail += ". " + lsHangWaits(h) + lsHangIO(h)
			switch {
			case h.ended > 0:
				f.Sev, f.Until = lsSevBad, h.ended
				f.Detail += fmt.Sprintf(" InnoDB ended the server at %s.", lsClock(h.ended))
			case h.resumed:
				f.Detail += " No report follows although the log goes on, so the waits ended without InnoDB ending the server."
			default:
				f.Sev = lsSevBad
				f.Detail += fmt.Sprintf(" The log ends at %s with the waits still being reported.", lsClock(s.LastTS))
			}
			f.Detail = strings.ReplaceAll(f.Detail, "  ", " ")
			f.Advice = fmt.Sprintf("The reports name the latches, not why the holder kept them. Look at the disk under the data directory first, from before %s: its latency, queue and errors (iostat, or the disk graphs in PMM), and the kernel log for I/O errors, a stalled device or a frozen file system. ", lsClock(began))
			switch {
			case h.core:
				f.Advice += "Then the core file the log says was written: it has the stack of every thread, the holder's too."
			case h.ended > 0:
				f.Advice += "The log mentions no core file. With core-file set under [mysqld], the next one has the stack of every thread, the holder's too."
			default:
				f.Advice += "While the server still hangs, a stack of every thread (gdb or pt-pmp) shows what the holder is doing."
			}
			out = append(out, f)
		}
	}
	return out
}

// lsHangEndText is InnoDB's own end in one clause, with the limit the log states and the signal.
func lsHangEndText(b *lsBundle, e lsEvent) string {
	limit := "InnoDB's limit"
	for _, s := range b.Sources {
		for _, h := range s.hangs {
			if s.Idx == e.Src && h.limit != "" && h.ended >= e.TS-1 && h.ended <= e.TS+1 {
				limit = h.limit + " seconds"
			}
		}
	}
	t := fmt.Sprintf("InnoDB ended the server itself at %s, after a semaphore wait of more than %s", lsClock(e.TS), limit)
	if sig := lsHangSignal(b, e); sig != "" {
		t += " (" + sig + ")"
	}
	return t
}

// lsHangSignal is the signal the crash handler recorded for InnoDB's own end, when it did.
func lsHangSignal(b *lsBundle, end lsEvent) string {
	for _, o := range b.Events {
		if o.Src == end.Src && o.hang && o.TS >= end.TS && o.TS-end.TS <= 60 && strings.HasPrefix(o.Label, "Server crashed — ") {
			return strings.TrimPrefix(o.Label, "Server crashed — ")
		}
	}
	return ""
}

// lsHangEnds tells the ends InnoDB made in one incident: the finding about them covers the
// whole bundle, and the same server can hang twice in one log.
func lsHangEnds(b *lsBundle, inc lsIncident) string {
	var out []string
	for _, st := range inc.Steps {
		if st.Label != lsLabelHangEnd {
			continue
		}
		for _, e := range b.Events {
			if e.No == st.Ev {
				out = append(out, lsNode(b, e.Src)+": "+lsHangEndText(b, e))
			}
		}
	}
	return strings.Join(out, " · ")
}
