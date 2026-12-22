package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// corereaders_verdict.go — the verdict, extended (spec sections 7 and 8).
//
// The banner is a short paragraph built from whatever readers have run, and it grows as more
// finish. Every clause names the reader it rests on. The class comes from the readers' facts
// (signal, sender, assertion, cluster status, kind hints) and the merged wait graph; where they say
// nothing new, today's stack diagnosis (gdbdiag.go) stands.

type coreClause struct {
	Text     string `json:"text"`
	Evidence string `json:"evidence,omitempty"` // a reader id
	From     string `json:"from,omitempty"`     // "diagnosis" when the clause is today's stack verdict
}

type coreTile struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Value    string `json:"value"`
	Sub      string `json:"sub,omitempty"`
	Tone     string `json:"tone,omitempty"` // bad | warn | ok, when the value says so
	Evidence string `json:"evidence,omitempty"`
}

type coreTime struct {
	NowLower string          `json:"now_lower,omitempty"`
	NowUpper string          `json:"now_upper,omitempty"`
	SpanS    *float64        `json:"span_s,omitempty"` // upper - lower, seconds
	Conflict bool            `json:"conflict,omitempty"`
	Sources  []coreTimeBound `json:"sources"`
	Events   []coreTimeEvent `json:"events"`
}

type coreTimeEvent struct {
	TS       string `json:"ts"`
	Label    string `json:"label"`
	Evidence string `json:"evidence,omitempty"`
}

type coreVerdict struct {
	Class     string       `json:"class"`
	Previous  string       `json:"previous,omitempty"` // today's stack verdict's class, when it differs
	Headline  string       `json:"headline"`
	Paragraph []coreClause `json:"paragraph"`
	Time      coreTime     `json:"time"`
	Tiles     []coreTile   `json:"tiles"`
	Roots     []coreRoot   `json:"roots"`
	Readers   []string     `json:"readers"` // the readers whose results this was built from
	// Beside is what was collected beside the core (its .beside directory), one line per file.
	Beside []coreBesideFile `json:"beside,omitempty"`
	// TakenBy: the Query Runner run that took this core (coreqrlink.go).
	TakenBy *coreQRLink `json:"takenBy,omitempty"`
}

// coreVerdictInput is everything the verdict is built from.
type coreVerdictInput struct {
	Envs   []*coreEnvelope // sorted by reader id
	Waits  *coreWaits
	Engine string // the core's engine, from the analysis target
	// What the open gdb session knows, when one is open on this core.
	SessionOpen   bool
	SessionSignal string      // "SIGABRT", "" when the core has none (a live core)
	Diagnosis     *gdbVerdict // today's stack verdict
	// Take: DBCanvas's record beside the core when it took it (corereaders_take.go).
	Take *coreTakeRecord
}

type coreFact struct {
	raw    json.RawMessage
	reader string
}

type coreSignalFact struct {
	No        int    `json:"no"`
	Name      string `json:"name"`
	SenderPID int64  `json:"sender_pid"`
	Self      *bool  `json:"self"`
	Code      *int   `json:"code"`
	Sender    string `json:"sender_name"`
}

type coreAssertFact struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

func mergeCoreFacts(envs []*coreEnvelope) map[string]coreFact {
	out := map[string]coreFact{}
	for _, e := range envs {
		if e == nil {
			continue
		}
		for k, v := range e.Facts {
			if _, ok := out[k]; ok || len(v) == 0 || string(v) == "null" {
				continue
			}
			out[k] = coreFact{raw: v, reader: e.Reader}
		}
	}
	return out
}

func (f coreFact) into(v any) bool { return f.raw != nil && json.Unmarshal(f.raw, v) == nil }

func (f coreFact) str() string {
	var s string
	if f.into(&s) {
		return s
	}
	return ""
}

func (f coreFact) num() (float64, bool) {
	var x float64
	if f.into(&x) {
		return x, true
	}
	return 0, false
}

// coreSemaphoreAbort reports whether an assertion is InnoDB's (or any) fatal long-wait monitor.
func coreSemaphoreAbort(texts ...string) bool {
	for _, t := range texts {
		t = strings.ToLower(t)
		for _, k := range []string{"semaphore", "srv_error_monitor", "sync0arr", "my-012872", "long wait", "watchdog"} {
			if strings.Contains(t, k) {
				return true
			}
		}
	}
	return false
}

// coreSignificant: a root with enough behind it to call the server hung.
func coreSignificant(r coreRoot) bool {
	if len(r.Cycle) > 0 {
		return true
	}
	if r.Behind >= 3 {
		return r.LongestS == nil || *r.LongestS >= 5
	}
	return r.Behind >= 2 && r.LongestS != nil && *r.LongestS >= 30
}

func buildCoreVerdict(in coreVerdictInput) coreVerdict {
	v := coreVerdict{Paragraph: []coreClause{}, Tiles: []coreTile{}, Roots: []coreRoot{}, Readers: []string{}}
	for _, e := range in.Envs {
		if e != nil {
			v.Readers = append(v.Readers, e.Reader)
		}
	}
	facts := mergeCoreFacts(in.Envs)
	w := in.Waits
	if w == nil {
		w = mergeCoreWaits(in.Envs)
	}
	var sig []coreRoot
	for _, r := range w.Roots {
		if coreSignificant(r) {
			sig = append(sig, r)
		}
	}
	v.Roots = w.Roots
	timeEnvs := in.Envs
	if e := coreTakeTimeEnvelope(in.Take, in.Envs); e != nil {
		timeEnvs = append(append([]*coreEnvelope{}, in.Envs...), e)
	}
	v.Time = combineCoreTime(timeEnvs)
	engine := facts["engine"].str()
	if engine == "" {
		engine = in.Engine
	}

	// The signal: the first reader that read a real one. si_signo 0 is no signal at all (a live
	// core has none), whatever name a reader gave it ("signal 0").
	var sf coreSignalFact
	hasSig, sigReader := false, ""
	for _, e := range in.Envs {
		var x coreSignalFact
		if e == nil || len(e.Facts["signal"]) == 0 || json.Unmarshal(e.Facts["signal"], &x) != nil || !coreRealSignal(x) {
			continue
		}
		sf, hasSig, sigReader = x, true, e.Reader
		break
	}
	// A live snapshot written by DBCanvas's core writer (its note, read by any.process) had no
	// signal: nothing a reader says about one overrides that.
	_, byWriter := facts["writer"]
	if byWriter {
		sf, hasSig, sigReader = coreSignalFact{}, false, ""
	}
	// DBCanvas's abort take, from its record beside the core, when any.process did not match it
	// (PXC re-test 4: the record was there, the sender was not named): the core says the
	// server's own handler re-raised the signal, the record says who sent it first.
	if hasSig && in.Take.isAbort() && in.Take.Sender > 0 && !strings.HasPrefix(sf.Sender, "DBCanvas") &&
		(sf.No == 6 || strings.EqualFold(sf.Name, "SIGABRT")) {
		f := false
		sf.Self, sf.SenderPID, sf.Sender = &f, in.Take.Sender, coreTakeSenderName
	}
	if !hasSig && in.SessionSignal != "" && !byWriter {
		sf.Name, hasSig = in.SessionSignal, true
		sigReader = ""
	}
	sigName := strings.ToUpper(sf.Name)
	if sigName == "" && sf.No != 0 {
		sigName = coreSignalNames[sf.No]
	}
	var proc struct {
		PID int64  `json:"pid"`
		Exe string `json:"exe"`
	}
	facts["process"].into(&proc)
	self := sf.Self != nil && *sf.Self
	if sf.Self == nil && sf.SenderPID > 0 && proc.PID > 0 && sf.SenderPID == proc.PID {
		self = true
	}
	// sent by another process: only with a sender's pid (si_pid 0 is the kernel, or no signal)
	fromOther := hasSig && sf.SenderPID > 0 && ((sf.Self != nil && !*sf.Self) || (proc.PID > 0 && sf.SenderPID != proc.PID && sf.Self == nil))
	// DBCanvas's own abort take (its record beside the core, read by any.process)
	byDBCanvas := fromOther && strings.HasPrefix(sf.Sender, "DBCanvas")
	var as coreAssertFact
	hasAssert := facts["assertion"].into(&as) && (as.Text != "" || as.File != "")
	hint := facts["kind_hint"].str()
	live := byWriter || facts["live"].str() == "true" || string(facts["live"].raw) == "true" || hint == "snapshot" ||
		(!hasSig && (in.SessionOpen || len(in.Envs) > 0) && hint == "")
	if hasSig && (sf.No != 0 || sigName != "") {
		live = hint == "snapshot"
	}
	var cl struct {
		Status string `json:"status"`
		View   any    `json:"view"`
		Size   any    `json:"size"`
	}
	facts["cluster"].into(&cl)
	diagText := ""
	if in.Diagnosis != nil {
		diagText = in.Diagnosis.Headline + " " + in.Diagnosis.Why
	}
	semAbort := hint == "hang-abort" || (hasAssert && coreSemaphoreAbort(as.Text, as.File)) ||
		(sigName == "SIGABRT" && coreSemaphoreAbort(diagText))

	// A clause about the signal (or its absence) cites the reader that read it; with the signal
	// from the open session, or none at all (a live core), the reader that said how the core was
	// written (PXC re-test: the live-core sentence had no evidence).
	sigEv := coreFirstNonEmpty(sigReader, facts["kind_hint"].reader, facts["writer"].reader, facts["process"].reader)
	add := func(text, ev string) { v.Paragraph = append(v.Paragraph, coreClause{Text: text, Evidence: ev}) }
	addRoots := func(lead string, max int) {
		for i, r := range sig {
			if i >= max {
				add(fmt.Sprintf("%d more root(s) with fewer threads behind them.", len(sig)-max), coreFirstOr(sig[max].Evidence))
				break
			}
			t := coreRootSentence(r, w)
			if i == 0 && lead != "" {
				t = lead + coreLowerFirst(t)
			}
			add(t, coreFirstOr(r.Evidence))
		}
	}
	addTime := func() {
		if t := coreTimeSentence(v.Time); t != "" {
			add(t, coreTimeEvidence(v.Time))
		}
	}

	nonPrimary := cl.Status != "" && !strings.EqualFold(cl.Status, "primary")
	switch {
	case hint == "cluster" || nonPrimary:
		v.Class = "cluster"
		st := cl.Status
		if st == "" {
			st = "not Primary"
		}
		v.Headline = "This node was out of the cluster's Primary component (" + st + ")."
		add(v.Headline, facts["cluster"].reader)
		if c := coreNonPrimaryClause(facts); c != nil {
			v.Paragraph = append(v.Paragraph, *c)
		}
		switch {
		case !hasSig:
		case byDBCanvas:
			add(fmt.Sprintf("Then DBCanvas took an abort core: its take, process %d, sent %s.", sf.SenderPID, sigName), sigEv)
		case fromOther:
			who := fmt.Sprintf("process %d", sf.SenderPID)
			if sf.Sender != "" {
				who += " (" + sf.Sender + ")"
			}
			add(fmt.Sprintf("Then another process, %s, sent %s.", who, sigName), sigEv)
		default:
			add(fmt.Sprintf("The process then stopped on %s.", sigName), sigEv)
		}
		if len(sig) > 0 {
			addRoots("Inside the server: ", 2)
		}

	case !live && hasSig && (hint == "killed" || sigName == "SIGKILL" || (fromOther && !(sigName == "SIGABRT" && len(sig) > 0))):
		v.Class = "killed"
		who := "another process"
		if sf.SenderPID > 0 {
			who = fmt.Sprintf("process %d", sf.SenderPID)
			if sf.Sender != "" {
				who += " (" + sf.Sender + ")"
			}
		}
		v.Headline = fmt.Sprintf("Killed: %s was sent by %s.", orUnknown(sigName), who)
		if byDBCanvas {
			v.Headline = fmt.Sprintf("DBCanvas took an abort core: its take, process %d, sent %s.", sf.SenderPID, orUnknown(sigName))
		}
		add(v.Headline, sigEv)
		if len(sig) > 0 {
			addRoots("Before that, the server was hung: ", 3)
		}

	case hint == "oom" || (in.Diagnosis != nil && strings.Contains(diagText, "bad_alloc")):
		v.Class = "out-of-memory"
		v.Headline = "An allocation failed: the server ran out of memory."
		add(v.Headline, facts["memory"].reader)
		if in.Diagnosis != nil && in.Diagnosis.Headline != "" {
			v.Paragraph = append(v.Paragraph, coreClause{Text: in.Diagnosis.Headline, From: "diagnosis"})
		}

	case semAbort || (sigName == "SIGABRT" && fromOther && len(sig) > 0):
		v.Class = "hang-abort"
		if len(sig) > 0 {
			r := sig[0]
			v.Headline = "Hung, then aborted: " + coreLowerFirst(coreRootSentence(r, w))
			addRoots("The server was hung underneath: ", 3)
		} else if len(w.Roots) > 0 {
			// roots, none wide enough to call the server hung by itself: the widest is still the answer
			r := w.Roots[0]
			v.Headline = "Hung, then aborted: " + coreLowerFirst(coreRootSentence(r, w))
			add("The server was stuck underneath: "+coreLowerFirst(coreRootSentence(r, w)), coreFirstOr(r.Evidence))
		} else {
			v.Headline = "The server aborted itself for a hang."
			ev := coreFirstNonEmpty(facts["assertion"].reader, coreReaderLike(in.Envs, "semaphores"), sigEv)
			if coreGraphRead(in.Envs) {
				add("The server aborted itself for a long wait; the readers that ran found no thread waiting on another, so what it was stuck on is not in the wait graph.", ev)
			} else {
				add("The server aborted itself for a long wait; the wait graph has not been read yet, so what it was stuck on is not known.", ev)
			}
		}
		switch {
		case hasAssert:
			t := "Then it aborted itself"
			if as.Text != "" {
				t += ": " + strings.TrimSuffix(as.Text, ".")
			}
			if as.File != "" {
				t += fmt.Sprintf(" (%s", as.File)
				if as.Line > 0 {
					t += fmt.Sprintf(":%d", as.Line)
				}
				t += ")"
			}
			add(t+".", facts["assertion"].reader)
		case fromOther && byDBCanvas:
			add(fmt.Sprintf("Then DBCanvas took an abort core: its take, process %d, sent %s.", sf.SenderPID, sigName), sigEv)
		case fromOther:
			who := fmt.Sprintf("process %d", sf.SenderPID)
			if sf.Sender != "" {
				who += " (" + sf.Sender + ")"
			}
			add(fmt.Sprintf("Then another process, %s, sent %s.", who, sigName), sigEv)
		case self:
			add("Then it aborted itself with "+orUnknown(sigName)+".", sigEv)
		default:
			add("Then it stopped on "+orUnknown(sigName)+".", sigEv)
		}
		if engine == "mysql" || engine == "galera" {
			add("InnoDB's semaphore monitor sees only InnoDB latches: waits on the redo log, the binary log and the slow log are invisible to it, so the latch it reported is a symptom, not the cause.",
				coreFirstNonEmpty(coreReaderLike(in.Envs, "semaphores"), facts["assertion"].reader, sigEv))
		}

	case live:
		if len(sig) > 0 {
			v.Class = "hang"
			v.Headline = "Hung: " + coreLowerFirst(coreRootSentence(sig[0], w))
			addRoots("", 3)
		} else {
			v.Class = "snapshot"
			v.Headline = "A live core: nothing had failed."
			// The same threshold as the roots told below (coreSignificant): a root with 5 behind
			// for 2 s is not yet a hang, and is said to be what it is (MySQL re-test 4, V-2).
			widest := coreRoot{}
			for _, r := range w.Roots {
				if r.Behind > widest.Behind {
					widest = r
				}
			}
			if widest.Behind > 0 {
				t := fmt.Sprintf("A core of a running process: it was not stopped by a signal, and no wait had lasted long enough to call it hung (the widest has %d behind it", widest.Behind)
				if widest.LongestS != nil {
					t += ", the longest for " + coreSecs(*widest.LongestS)
				}
				add(t+").", sigEv)
			} else {
				add("A core of a running process: it was not stopped by a signal, and no thread waited on another.", sigEv)
			}
			if s := coreSessionsSentence(facts); s != nil {
				v.Paragraph = append(v.Paragraph, *s)
			}
		}

	default:
		dominant := false
		if len(sig) > 0 {
			thr, _ := facts["threads"].num()
			dominant = thr > 0 && float64(sig[0].Behind) >= thr/2
		}
		if dominant {
			v.Class = "hang"
			v.Headline = "Hung: " + coreLowerFirst(coreRootSentence(sig[0], w))
			addRoots("", 3)
			if hasSig {
				add("The core was written on "+sigName+".", sigEv)
			}
			break
		}
		if in.Diagnosis != nil && in.Diagnosis.Class != "" && in.Diagnosis.Class != "unknown" {
			v.Class = in.Diagnosis.Class
			v.Headline = in.Diagnosis.Headline
			v.Paragraph = append(v.Paragraph, coreClause{Text: in.Diagnosis.Headline, From: "diagnosis"})
			if in.Diagnosis.Why != "" {
				v.Paragraph = append(v.Paragraph, coreClause{Text: in.Diagnosis.Why, From: "diagnosis"})
			}
		} else if hasAssert {
			v.Class = "assertion"
			v.Headline = "An assertion failed: " + orUnknown(as.Text)
			add(v.Headline, facts["assertion"].reader)
		} else if hasSig {
			v.Class = "signal"
			v.Headline = "The process stopped on " + sigName + "."
			add(v.Headline, sigEv)
		} else {
			v.Class = "unknown"
			v.Headline = "Nothing has been read from this core yet."
			add("No reader has run yet: run the cheap readers to see what was happening.", "")
		}
		if len(sig) > 0 {
			addRoots("Meanwhile: ", 2)
		}
	}
	if c := coreFlowClause(facts); c != nil && v.Class != "cluster" {
		v.Paragraph = append(v.Paragraph, *c)
	}
	if v.Class != "unknown" {
		for _, c := range coreOtherWaits(w, sig) {
			add(c.Text, c.Evidence)
		}
	}
	addTime()
	v.Tiles = buildCoreTiles(facts, w)
	if in.Diagnosis != nil && in.Diagnosis.Class != "" && in.Diagnosis.Class != v.Class {
		v.Previous = in.Diagnosis.Class
	}
	return v
}

func coreFirstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// coreReaderLike is the id of a reader that ran whose id contains part ("semaphores").
func coreReaderLike(envs []*coreEnvelope, part string) string {
	for _, e := range envs {
		if e != nil && strings.Contains(e.Reader, part) {
			return e.Reader
		}
	}
	return ""
}

// coreGraphRead: some reader that ran contributes to the wait graph (it may have found nothing).
func coreGraphRead(envs []*coreEnvelope) bool {
	for _, e := range envs {
		if e != nil && e.OK && (e.Graph != nil || strings.Contains(e.Reader, "semaphores") || strings.Contains(e.Reader, "syscalls") ||
			strings.Contains(e.Reader, "mdl") || strings.Contains(e.Reader, "rowlocks") || strings.Contains(e.Reader, "locks")) {
			return true
		}
	}
	return false
}

// coreFlowClause: what galera.flow says about flow control, when it is on (PXC re-test: the
// verdict said nothing while this node throttled the cluster).
func coreFlowClause(facts map[string]coreFact) *coreClause {
	f, ok := facts["flow_control"]
	if !ok {
		return nil
	}
	var fc struct {
		Who       string `json:"who"`
		StopCount int    `json:"stop_count"`
		Queue     *int   `json:"queue"`
		Upper     *int   `json:"upper"`
	}
	if !f.into(&fc) {
		return nil
	}
	switch fc.Who {
	case "self":
		t := "Flow control: this node throttles the cluster"
		if fc.Queue != nil && fc.Upper != nil {
			t += fmt.Sprintf(": its receive queue (%d) is at or over the upper limit (%d)", *fc.Queue, *fc.Upper)
		}
		return &coreClause{Text: t + ", so every member's writes wait until it drains.", Evidence: f.reader}
	case "others":
		t := "Flow control: replication is paused by another member"
		if fc.StopCount > 1 {
			t = fmt.Sprintf("Flow control: replication is paused by %d other members", fc.StopCount)
		}
		return &coreClause{Text: t + "; which one is not in this core.", Evidence: f.reader}
	}
	return nil
}

// coreOtherWaitKinds are waits outside the process that the roots' sentences do not tell: a
// write that waits for its write concern, a replica's acknowledgements, flow control.
var coreOtherWaitKinds = map[string]string{"write concern": "for write concern", "replication": "for replication", "flow control": "for flow control"}

// coreOtherWaits: one clause per kind of such wait on something that waits on nothing itself (a
// peer, the replica set's acknowledgements), so it is not under a root already told (MongoDB
// re-test: the graph had opid 289794 waiting for write concern; the verdict did not say so).
func coreOtherWaits(w *coreWaits, sig []coreRoot) []coreClause {
	told := map[string]bool{}
	for _, r := range sig {
		told[r.ID] = true
	}
	hasOut := map[string]bool{}
	for _, e := range w.Edges {
		hasOut[e.From] = true
	}
	type grp struct {
		who      []string
		to, ev   string
		longest  *float64
		kindWord string
	}
	var order []string
	groups := map[string]*grp{}
	for _, e := range w.Edges {
		word, ok := coreOtherWaitKinds[e.Kind]
		if !ok || hasOut[e.To] || told[e.To] {
			continue
		}
		g := groups[e.Kind]
		if g == nil {
			g = &grp{to: e.To, ev: e.Evidence, kindWord: word}
			groups[e.Kind] = g
			order = append(order, e.Kind)
		}
		g.who = append(g.who, coreNodeName(e.From, w))
		if e.SinceS != nil && (g.longest == nil || *e.SinceS > *g.longest) {
			g.longest = e.SinceS
		}
	}
	var out []coreClause
	for _, k := range order {
		g := groups[k]
		who := strings.Join(g.who, ", ")
		if len(g.who) > 3 {
			who = strings.Join(g.who[:3], ", ") + fmt.Sprintf(" and %d more", len(g.who)-3)
		}
		t := fmt.Sprintf("Also, %d %s %s: %s, on %s", len(g.who), plural(len(g.who), "waits", "wait"), g.kindWord, who, coreNodeName(g.to, w))
		if g.longest != nil {
			t += " for " + coreSeconds(*g.longest)
		}
		out = append(out, coreClause{Text: t + ".", Evidence: g.ev})
	}
	return out
}

// coreRealSignal: a signal fact that names a signal the process received (si_signo != 0).
func coreRealSignal(x coreSignalFact) bool {
	if x.No != 0 {
		return true
	}
	n := strings.ToLower(strings.TrimSpace(x.Name))
	return n != "" && n != "0" && n != "signal 0" && n != "none"
}

var coreSignalNames = map[int]string{1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP", 6: "SIGABRT",
	7: "SIGBUS", 8: "SIGFPE", 9: "SIGKILL", 11: "SIGSEGV", 13: "SIGPIPE", 14: "SIGALRM", 15: "SIGTERM", 31: "SIGSYS"}

// coreRootSentence: "12 threads wait behind thread 25839 (log writer), which waits on disk:
// pwrite64 on ./#innodb_redo/#ib_redo182 for 947 s."
func coreRootSentence(r coreRoot, w *coreWaits) string {
	name := coreNodeName(r.ID, w)
	if len(r.Cycle) > 0 {
		var names []string
		for _, id := range r.Cycle {
			names = append(names, coreNodeName(id, w))
		}
		return fmt.Sprintf("Deadlock between %s; %d wait behind them.", strings.Join(names, ", "), r.Behind)
	}
	s := fmt.Sprintf("%d %s behind %s", r.Behind, plural(r.Behind, "waits", "wait"), name)
	n := w.byID[r.ID]
	idle, doing := "", ""
	if n != nil {
		idle, doing = coreIdleState(n), coreTrimStatement(n.Doing)
	}
	if len(r.Holds) > 0 {
		s += ", which holds " + strings.Join(r.Holds, ", ")
		if len(r.WaitsOn) > 0 || idle != "" || doing != "" {
			s += " and"
		}
	} else if len(r.WaitsOn) > 0 || idle != "" || doing != "" {
		s += ", which"
	}
	if len(r.WaitsOn) > 0 {
		e := r.WaitsOn[0]
		what := e.Object
		if what == "" {
			what = coreNodeName(e.To, w)
		} else if n := w.byID[e.To]; n != nil && n.Label != "" && !strings.Contains(what, n.Label) {
			what += " on " + n.Label
		}
		s += fmt.Sprintf(" waits on %s: %s", orUnknown(e.Kind), what)
		if e.SinceS != nil {
			s += " for " + coreSeconds(*e.SinceS)
		}
	} else if idle != "" {
		// an idle session holding what others want: its last statement is history, not work
		s += " is " + idle
		if doing != "" {
			s += " (last statement: " + doing + ")"
		}
	} else if doing != "" && coreWaitsForClient(doing) {
		// a session in ppoll/recv on its socket is idle, waiting for its client to send the
		// next statement (MySQL re-test 4, V-1: "is running ppoll(fds 36)")
		s += " is idle, waiting for its client (" + doing + ")"
	} else if doing != "" {
		s += " is running " + doing
	}
	if len(r.WaitsOn) == 0 && r.LongestS != nil {
		s += fmt.Sprintf("; the longest has waited %s", coreSeconds(*r.LongestS))
	}
	return s + "."
}

// coreWaitsForClient: what a node is "doing" is a wait for its client on the socket, not work.
var coreClientWaitRe = regexp.MustCompile(`^(ppoll|poll|epoll_wait|epoll_pwait|select|pselect6|recv|recvfrom|recvmsg)\(`)

func coreWaitsForClient(doing string) bool {
	return coreClientWaitRe.MatchString(strings.TrimSpace(doing))
}

// coreIdleState is "idle in transaction" (the session's own words) for a node that is idle
// between statements, "" for one that runs or whose state is not known.
func coreIdleState(n *coreNode) string {
	sub := strings.TrimSpace(strings.SplitN(n.Sub, " · ", 2)[0])
	if n.State == "idle" || (n.State == "" && strings.HasPrefix(strings.ToLower(sub), "idle")) {
		if strings.HasPrefix(strings.ToLower(sub), "idle") {
			return sub
		}
		return "idle"
	}
	return ""
}

// coreTrimStatement makes a statement fit in a sentence: one line, no trailing semicolon (the
// sentence's own punctuation follows it), at most 160 characters.
func coreTrimStatement(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	q = strings.TrimRight(q, "; ")
	if r := []rune(q); len(r) > 160 {
		q = string(r[:159]) + "…"
	}
	return q
}

func coreNodeName(id string, w *coreWaits) string {
	n := w.byID[id]
	if n == nil {
		return id
	}
	kind, num, _ := strings.Cut(id, ":")
	base := kind + " " + num
	if kind == "obj" || kind == "file" || kind == "disk" || kind == "peer" {
		base = num
	}
	if n.Label != "" && n.Label != num && n.Label != base {
		if kind == "obj" || kind == "file" || kind == "disk" || kind == "peer" {
			return n.Label
		}
		return base + " (" + n.Label + ")"
	}
	return base
}

func coreSeconds(s float64) string {
	if s < 10 {
		return fmt.Sprintf("%.1f s", s)
	}
	return fmt.Sprintf("%.0f s", s)
}

func coreLowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func coreFirstOr(xs []string) string {
	if len(xs) > 0 {
		return xs[0]
	}
	return ""
}

func coreSessionsSentence(facts map[string]coreFact) *coreClause {
	f, ok := facts["sessions"]
	if !ok {
		return nil
	}
	if t := coreSessionsValue(f); t != "" {
		return &coreClause{Text: "Sessions: " + t + ".", Evidence: f.reader}
	}
	return nil
}

func coreSessionsValue(f coreFact) string {
	if n, ok := f.num(); ok {
		return fmt.Sprintf("%.0f", n)
	}
	var s struct {
		Total   *float64 `json:"total"`
		Running *float64 `json:"running"`
		Waiting *float64 `json:"waiting"`
		Idle    *float64 `json:"idle"`
	}
	if !f.into(&s) {
		return ""
	}
	var parts []string
	for _, p := range []struct {
		v *float64
		n string
	}{{s.Running, "running"}, {s.Waiting, "waiting"}, {s.Idle, "idle"}} {
		if p.v != nil {
			parts = append(parts, fmt.Sprintf("%.0f %s", *p.v, p.n))
		}
	}
	out := strings.Join(parts, ", ")
	if s.Total != nil {
		if out != "" {
			return fmt.Sprintf("%.0f (%s)", *s.Total, out)
		}
		return fmt.Sprintf("%.0f", *s.Total)
	}
	return out
}

// coreEdgeLongest is how long an edge's wait may have lasted: its upper bound when it has one.
func coreEdgeLongest(e coreEdge) *float64 {
	if e.SinceSMax != nil && (e.SinceS == nil || *e.SinceSMax > *e.SinceS) {
		return e.SinceSMax
	}
	return e.SinceS
}

func buildCoreTiles(facts map[string]coreFact, w *coreWaits) []coreTile {
	tiles := []coreTile{}
	if n, ok := facts["threads"].num(); ok {
		tiles = append(tiles, coreTile{Key: "threads", Label: "Threads", Value: fmt.Sprintf("%.0f", n), Evidence: facts["threads"].reader})
	}
	if f, ok := facts["sessions"]; ok {
		if t := coreSessionsValue(f); t != "" {
			tiles = append(tiles, coreTile{Key: "sessions", Label: "Sessions", Value: t, Evidence: f.reader})
		}
	}
	// The longest wait is the edge with the longest time, its upper bound included: InnoDB's sync
	// array knows a wait only as a range (since_s 0.0, since_s_max 146), and the tile said "0.0 s"
	// (MySQL re-test).
	var longest *coreEdge
	longestS := -1.0
	for i := range w.Edges {
		e := &w.Edges[i]
		if d := coreEdgeLongest(*e); d != nil && *d > longestS {
			longest, longestS = e, *d
		}
	}
	if longest != nil {
		tone := ""
		if longestS >= 60 {
			tone = "bad"
		} else if longestS >= 5 {
			tone = "warn"
		}
		val := coreSeconds(longestS)
		if longest.SinceSMax != nil && *longest.SinceSMax == longestS && (longest.SinceS == nil || *longest.SinceS < longestS) {
			val = "up to " + val
		}
		tiles = append(tiles, coreTile{Key: "longest_wait", Label: "Longest wait", Value: val, Sub: longest.Kind + ": " + longest.Object, Tone: tone, Evidence: longest.Evidence})
	}
	if len(w.Roots) > 0 {
		tiles = append(tiles, coreTile{Key: "roots", Label: "Wait roots", Value: fmt.Sprintf("%d (widest: %d behind)", len(w.Roots), w.Roots[0].Behind), Evidence: coreFirstOr(w.Roots[0].Evidence)})
	}
	for _, t := range []struct{ key, label, unit string }{
		{"history_list_length", "History list", ""},
		{"checkpoint_age", "Checkpoint age", " bytes"},
		{"replication_lag_s", "Replication lag", " s"},
	} {
		if n, ok := facts[t.key].num(); ok {
			tiles = append(tiles, coreTile{Key: t.key, Label: t.label, Value: fmt.Sprintf("%.0f%s", n, t.unit), Evidence: facts[t.key].reader})
		}
	}
	var cl struct {
		Status string `json:"status"`
	}
	if facts["cluster"].into(&cl) && cl.Status != "" {
		tone := "ok"
		if !strings.EqualFold(cl.Status, "primary") {
			tone = "bad"
		}
		tiles = append(tiles, coreTile{Key: "cluster", Label: "Cluster", Value: cl.Status, Tone: tone, Evidence: facts["cluster"].reader})
	}
	// Readers may add their own tiles: facts.tiles = [{key, label, value}].
	var extra []coreTile
	if facts["tiles"].into(&extra) {
		for _, t := range extra {
			if t.Evidence == "" {
				t.Evidence = facts["tiles"].reader
			}
			if t.Label != "" {
				tiles = append(tiles, t)
			}
		}
	}
	return tiles
}

const coreTSLayout = "2006-01-02T15:04:05.000Z07:00"

// coreSameInstantSlack: two readers' stamps this close are one instant.
const coreSameInstantSlack = 5 * time.Millisecond

// coreClockSlack is how far a lower bound may pass an upper one before the clocks "disagree".
const coreClockSlack = 250 * time.Millisecond

// combineCoreTime: "now" lies between the newest lower bound and the oldest upper bound. A point
// (the core file's own timestamp, coredumpctl's) counts as both.
func combineCoreTime(envs []*coreEnvelope) coreTime {
	ct := coreTime{Sources: []coreTimeBound{}, Events: []coreTimeEvent{}}
	var lo, hi, point time.Time
	var inferredLo []int // indexes into ct.Sources of inferred lower bounds, weighed last
	for _, e := range envs {
		if e == nil {
			continue
		}
		for _, b := range e.Time {
			t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(b.TS))
			if err != nil {
				continue
			}
			b.Reader = e.Reader
			if t2, ok := coreWholeSecondUpper(b, t); ok {
				t = t2
				b.TS = t.Format(coreTSLayout)
			}
			if strings.Contains(b.Source, "monotonic") && strings.Contains(b.Source, "aligned") {
				b.Inferred = true // envelopes read before galera.errorlog said so
			}
			ct.Sources = append(ct.Sources, b)
			if b.Inferred && b.Bound == "lower" {
				inferredLo = append(inferredLo, len(ct.Sources)-1)
				continue
			}
			if b.Bound == "lower" || b.Bound == "point" {
				if lo.IsZero() || t.After(lo) {
					lo = t
				}
			}
			if b.Bound == "upper" || b.Bound == "point" {
				if hi.IsZero() || t.Before(hi) {
					hi = t
				}
			}
			if b.Bound == "point" && point.IsZero() {
				point = t
			}
		}
	}
	// An inferred lower bound yields to the read ones: past the read upper bound it is set aside,
	// not a disagreement of the clocks (PXC re-test: Galera's monotonic clock aligned to UTC said
	// 06:20:02.467, systemd-coredump's name 06:20:02.000 with its second of slack).
	for _, i := range inferredLo {
		t, _ := time.Parse(time.RFC3339Nano, ct.Sources[i].TS)
		if !hi.IsZero() && t.After(hi.Add(coreClockSlack)) {
			ct.Sources[i].SetAside = true
			continue
		}
		if lo.IsZero() || t.After(lo) {
			lo = t
		}
	}
	sort.SliceStable(ct.Sources, func(i, j int) bool {
		ti, _ := time.Parse(time.RFC3339Nano, ct.Sources[i].TS)
		tj, _ := time.Parse(time.RFC3339Nano, ct.Sources[j].TS)
		return ti.Before(tj)
	})
	// The same bound from several readers (each postgres/mysql reader reports the newest
	// timestamp it saw) is one source and one event; so is the same instant within a few ms from
	// two readers in their own words (B6: a futex deadline from any.syscalls and mysql.time), its
	// sources merged.
	srcs := ct.Sources[:0]
	for _, b := range ct.Sources {
		t, _ := time.Parse(time.RFC3339Nano, b.TS)
		merged := false
		for i := len(srcs) - 1; i >= 0; i-- {
			p := &srcs[i]
			pt, _ := time.Parse(time.RFC3339Nano, p.TS)
			if t.Sub(pt) > coreSameInstantSlack {
				break
			}
			if p.Bound != b.Bound || p.SetAside != b.SetAside {
				continue
			}
			// the same words in other punctuation ("X: LWP 1, futex" and "X (LWP 1, futex)") are
			// one source (MySQL re-test 4)
			if b.Source != "" && !strings.Contains(coreWordsKey(p.Source), coreWordsKey(b.Source)) {
				p.Source += " · also: " + b.Source
			}
			if b.Bound == "lower" && t.After(pt) {
				p.TS = b.TS // the merged lower bound is the newer of the two
			}
			merged = true
			break
		}
		if !merged {
			srcs = append(srcs, b)
		}
	}
	ct.Sources = srcs
	for _, b := range ct.Sources {
		if b.Source == "" {
			continue
		}
		t, _ := time.Parse(time.RFC3339Nano, b.TS)
		if n := len(ct.Events); n > 0 {
			pt, _ := time.Parse(time.RFC3339Nano, ct.Events[n-1].TS)
			if t.Sub(pt) <= coreSameInstantSlack && (ct.Events[n-1].Label == b.Source || strings.Contains(ct.Events[n-1].Label, b.Source)) {
				continue
			}
		}
		ct.Events = append(ct.Events, coreTimeEvent{TS: t.Format(coreTSLayout), Label: b.Source, Evidence: b.Reader})
	}
	if !lo.IsZero() {
		ct.NowLower = lo.Format(coreTSLayout)
	}
	if !hi.IsZero() {
		ct.NowUpper = hi.Format(coreTSLayout)
	}
	if !lo.IsZero() && !hi.IsZero() && hi.Before(lo) && lo.Sub(hi) <= coreClockSlack {
		// A few ms either way is clock granularity (Valkey's cached clocks are refreshed by its
		// cron, up to 100 ms apart from the writer's clock), not a disagreement: the point wins.
		p := hi
		if !point.IsZero() {
			p = point
		}
		lo, hi = p, p
		ct.NowLower, ct.NowUpper = p.Format(coreTSLayout), p.Format(coreTSLayout)
	}
	if !lo.IsZero() && !hi.IsZero() {
		d := hi.Sub(lo).Seconds()
		if d < 0 {
			ct.Conflict = true
		}
		d = math.Round(d*1000) / 1000
		ct.SpanS = &d
	}
	return ct
}

// coreWholeSecondUpper: systemd-coredump's file name carries microseconds but is filled from the
// kernel's whole-second %t, so as an upper bound it holds only up to the next second. Envelopes
// read before any.process said so (its source then names the whole seconds) get the slack here.
func coreWholeSecondUpper(b coreTimeBound, t time.Time) (time.Time, bool) {
	if b.Bound != "upper" || t.Nanosecond() != 0 || !strings.Contains(b.Source, "systemd-coredump") || strings.Contains(b.Source, "whole seconds") {
		return t, false
	}
	return t.Add(time.Second), true
}

// coreTimeEvidence is the reader whose bound the time sentence quotes: the point, else the bound
// equal to the newest lower (or the oldest upper) one.
func coreTimeEvidence(t coreTime) string {
	for _, want := range []struct{ bound, ts string }{{"point", t.NowLower}, {"lower", t.NowLower}, {"upper", t.NowUpper}, {"point", t.NowUpper}} {
		for _, s := range t.Sources {
			if s.Bound == want.bound && want.ts != "" && coreSameInstant(s.TS, want.ts) {
				return s.Reader
			}
		}
	}
	return ""
}

func coreTimeSentence(t coreTime) string {
	src := func(ts, bound string) string {
		for _, s := range t.Sources {
			if (s.Bound == bound || s.Bound == "point") && coreSameInstant(s.TS, ts) && s.Source != "" {
				return " (" + s.Source + ")"
			}
		}
		return ""
	}
	switch {
	case t.Conflict:
		return fmt.Sprintf("The clocks in this core disagree: the newest thing recorded (%s) is after the earliest deadline (%s); times are shown as read.", t.NowLower, t.NowUpper)
	case t.NowLower != "" && t.NowUpper != "" && t.SpanS != nil && *t.SpanS == 0:
		return "The core was taken at " + t.NowLower + src(t.NowLower, "point") + "."
	case t.NowLower != "" && t.NowUpper != "":
		return fmt.Sprintf("The core was taken between %s%s and %s%s.", t.NowLower, src(t.NowLower, "lower"), t.NowUpper, src(t.NowUpper, "upper"))
	case t.NowLower != "":
		return "The core was taken after " + t.NowLower + src(t.NowLower, "lower") + "."
	case t.NowUpper != "":
		return "The core was taken before " + t.NowUpper + src(t.NowUpper, "upper") + "."
	}
	return ""
}

func coreSameInstant(a, b string) bool {
	ta, e1 := time.Parse(time.RFC3339Nano, a)
	tb, e2 := time.Parse(time.RFC3339Nano, b)
	return e1 == nil && e2 == nil && ta.Equal(tb)
}

// coreNonPrimaryClause is when a Galera node left the Primary component and whom it lost, as the
// Cluster tab's line says it (coreModel.js clusterSummary): "It was non-Primary since 08:18:23.630
// UTC, having lost pxc-1 and pxc-2 (last Primary view 5: pxc-1, pxc-2, pxc-3)." From galera.view's
// cluster fact and galera.errorlog's cluster_events; nil when neither says more than the headline.
func coreNonPrimaryClause(facts map[string]coreFact) *coreClause {
	var cl struct {
		Status      string   `json:"status"`
		Primary     *bool    `json:"primary"`
		Members     []string `json:"members"`
		LastPrimary *struct {
			ConfID  any      `json:"conf_id"`
			Members []string `json:"members"`
		} `json:"last_primary"`
	}
	facts["cluster"].into(&cl)
	var ev struct {
		NonPrimarySince string `json:"non_primary_since"`
	}
	facts["cluster_events"].into(&ev)
	if cl.Primary != nil && *cl.Primary {
		return nil
	}
	st := coreOr(cl.Status, "non-Primary")
	t := "It was " + st
	ev0 := facts["cluster"].reader
	if ev.NonPrimarySince != "" {
		t += " since " + coreClockText(ev.NonPrimarySince)
		ev0 = facts["cluster_events"].reader
	}
	lost := ""
	if cl.LastPrimary != nil && len(cl.LastPrimary.Members) > 0 {
		now := map[string]bool{}
		for _, m := range cl.Members {
			now[m] = true
		}
		var gone []string
		for _, m := range cl.LastPrimary.Members {
			if m != "" && !now[m] {
				gone = append(gone, m)
			}
		}
		if len(gone) > 0 {
			lost = ", having lost " + coreAndList(gone)
		}
		lost += fmt.Sprintf(" (last Primary view %v: %s)", cl.LastPrimary.ConfID, strings.Join(cl.LastPrimary.Members, ", "))
	}
	if ev.NonPrimarySince == "" && lost == "" {
		return nil
	}
	return &coreClause{Text: t + lost + ".", Evidence: ev0}
}

// coreAndList: "a", "a and b", "a, b and c".
func coreAndList(xs []string) string {
	if len(xs) <= 1 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}

// coreWordsKey is a text's words (letters and digits), lower case, one space apart.
func coreWordsKey(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}
