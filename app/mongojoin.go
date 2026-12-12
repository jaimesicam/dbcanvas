package main

// What the log adds to a finding the metrics made.
//
// The metrics time an event and measure its cost; they cannot say what it was. A process
// that stops shows as samples that end, and whether it was shut down, crashed or was
// killed is in the last lines of its log, or in their absence. A rate of failed commands
// is a number; the log has their names. This file reads just those lines, for just the
// findings that need them.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// mlLineTime reads the time a structured log line was written, or 0.
func mlLineTime(line []byte) float64 {
	i := bytes.Index(line, []byte(`"$date":"`))
	if i < 0 || i > 40 {
		return 0
	}
	rest := line[i+9:]
	j := bytes.IndexByte(rest, '"')
	if j < 19 || j > 40 {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, string(rest[:j]))
	if err != nil {
		return 0
	}
	return float64(t.UnixNano()) / 1e9
}

// mlWindow returns the lines of a log written in [from, to]. A log is in time order, so
// each end is found by bisection and nothing outside is read.
func mlWindow(raw []byte, from, to float64) []byte {
	lineAt := func(p int) (end int, t float64) {
		e := bytes.IndexByte(raw[p:], '\n')
		if e < 0 {
			return len(raw), mlLineTime(raw[p:])
		}
		return p + e + 1, mlLineTime(raw[p : p+e])
	}
	first := func(t float64) int { // the first line written at or after t
		lo, hi := 0, len(raw)
		for hi-lo > 8192 {
			mid := (lo + hi) / 2
			nl := bytes.IndexByte(raw[mid:hi], '\n')
			if nl < 0 {
				hi = mid
				continue
			}
			p := mid + nl + 1
			q, lt := p, 0.0
			for q < hi && lt == 0 {
				var e int
				e, lt = lineAt(q)
				if lt == 0 {
					q = e
				}
			}
			if lt == 0 || lt >= t {
				hi = mid
			} else {
				lo = p
			}
		}
		for lo < len(raw) {
			e, lt := lineAt(lo)
			if lt >= t {
				return lo
			}
			lo = e
		}
		return len(raw)
	}
	a := first(from)
	b := first(math.Nextafter(to, math.Inf(1)))
	if b < a {
		b = a
	}
	return raw[a:b]
}

// mlSlowLines keeps the slow-operation lines of a log and drops the rest, so that only
// they are parsed: on a busy member they are a few percent of its lines.
func mlSlowLines(raw []byte) []byte {
	key := []byte(`"id":51803,`)
	var out []byte
	for len(raw) > 0 {
		i := bytes.Index(raw, key)
		if i < 0 {
			break
		}
		start := bytes.LastIndexByte(raw[:i], '\n') + 1
		end := bytes.IndexByte(raw[i:], '\n')
		if end < 0 {
			end = len(raw)
		} else {
			end += i + 1
		}
		out = append(out, raw[start:end]...)
		if end == len(raw) && (len(out) == 0 || out[len(out)-1] != '\n') {
			out = append(out, '\n')
		}
		raw = raw[end:]
	}
	return out
}

// slowOps are the slow operations a process recorded in [from, to], from whichever of
// its log and its profiler documents held more, and which that was.
func (ws *mdWorkspace) slowOps(n *mdNode, from, to float64) (recs []lsMongoRecord, source string, other int) {
	var logRecs []lsMongoRecord
	if raw := ws.logRaw(n); raw != nil {
		logRecs = msInWindow(lsFoldMongo(mlSlowLines(mlWindow(raw, from, to))), from, to)
	}
	profRecs := msInWindow(ws.loadProfile(n.Key), from, to)
	if len(profRecs) > len(logRecs) {
		return profRecs, "profiler", len(logRecs)
	}
	if len(logRecs) == 0 {
		return nil, "", 0
	}
	return logRecs, "log", len(profRecs)
}

// mlStatementRules are the findings a statement can be named for, and the counter that
// says how much of the same thing the server did in all.
var mlStatementRules = map[string]string{
	"scan":        "serverStatus.metrics.queryExecutor.scannedObjects",
	"cache-read":  "serverStatus.wiredTiger.cache.bytes read into cache",
	"conflicts":   "",
	"latency":     "",
	"index-build": "",
	"sort-spill":  "",
}

// mlStatementJoin names the statement behind a finding from what the process recorded
// over the finding's span.
func mlStatementJoin(ws *mdWorkspace, node *mdNode, f *fdFinding) {
	counter, ok := mlStatementRules[f.Rule]
	if !ok || (f.Rule == "latency" && f.Cause != "") {
		return
	}
	recs, source, _ := ws.slowOps(node, f.From-1, f.To+5)
	if len(recs) == 0 {
		return
	}
	st, _ := lsMongoScanSlow(recs)
	msEnrich(recs, &st, f.From-1, f.To+5)
	counted := math.NaN()
	if counter != "" {
		if c, err := node.capture(); err == nil {
			counted = c.delta(counter, f.From-1, f.To+5)
		}
	}
	s := msStatementFor(f.Rule, st, counted, source)
	if s == nil {
		return
	}
	f.Statement = s
	if s.Advice != "" && f.Rule == "scan" {
		f.Action = s.Advice
	}
}

// mlStart is one "MongoDB starting" line and how the process before it ended.
type mlStart struct {
	At float64 // the new process's first line
	// LastBefore is the time of the last line the previous process wrote, 0 when this is
	// the log's first start.
	LastBefore float64
	// Clean is true when the lines before it are a shutdown; Signal names what asked for
	// it when the log says; Fatal when the last lines include a fatal assertion.
	Clean  bool
	Signal string
	Fatal  bool
	// AskedAt is when the previous process was asked to stop (a signal or a shutdown
	// command) when it never finished shutting down: it was killed part way.
	AskedAt float64
}

// mlStarts finds every process start in a log.
func mlStarts(raw []byte) []mlStart {
	var out []mlStart
	marker := []byte(`"id":4615611,`)
	var recent [][]byte // the last lines seen, newest last
	// Since the last start: the latest request to stop, and whether a shutdown completed.
	asked, askedSig, completed := 0.0, "", false
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		line := raw
		if nl >= 0 {
			line, raw = raw[:nl], raw[nl+1:]
		} else {
			raw = nil
		}
		if len(line) == 0 {
			continue
		}
		if bytes.Contains(line, marker) {
			s := mlStart{At: mlLineTime(line)}
			shutAt := 0.0
			for k := len(recent) - 1; k >= 0; k-- {
				l := recent[k]
				// A new process writes a few lines before it announces itself; they are
				// its own, not the end of the one before. A shutdown's own lines can be
				// as little as a second before the next start, so they are looked for
				// closer in than the last line is.
				lt := mlLineTime(l)
				if lt == 0 || lt > s.At-0.2 {
					continue
				}
				if s.LastBefore == 0 && lt <= s.At-1.5 {
					s.LastBefore = lt
				}
				switch {
				case bytes.Contains(l, []byte(`shutdown complete`)) || bytes.Contains(l, []byte(`"msg":"Shutting down`)) || bytes.Contains(l, []byte(`Shutdown: `)):
					s.Clean = true
					shutAt = math.Max(shutAt, lt)
				case bytes.Contains(l, []byte(`Received signal`)):
					s.Clean = true
					shutAt = math.Max(shutAt, lt)
					if i := bytes.Index(l, []byte(`"signalName":"`)); i >= 0 {
						rest := l[i+14:]
						if j := bytes.IndexByte(rest, '"'); j > 0 && j < 40 {
							s.Signal = string(rest[:j])
						}
					}
				case bytes.Contains(l, []byte(`"s":"F"`)):
					s.Fatal = true
				}
			}
			if shutAt > s.LastBefore {
				s.LastBefore = shutAt
			}
			// Asked to stop, and never finished: a shutdown that ran out of time and was
			// killed (a service manager's stop timeout), not an orderly one.
			if asked > 0 && !completed && !s.Fatal {
				s.Clean, s.AskedAt = false, asked
				if s.Signal == "" {
					s.Signal = askedSig
				}
			}
			asked, askedSig, completed = 0, "", false
			out = append(out, s)
			recent = recent[:0]
		}
		switch {
		case bytes.Contains(line, []byte(`"msg":"Received signal"`)) || bytes.Contains(line, []byte(`"id":4784901,`)):
			asked = mlLineTime(line)
			if i := bytes.Index(line, []byte(`"error":"`)); i >= 0 {
				rest := line[i+9:]
				if j := bytes.IndexByte(rest, '"'); j > 0 && j < 40 {
					askedSig = string(rest[:j])
				}
			}
		case bytes.Contains(line, []byte(`shutdown complete`)) || bytes.Contains(line, []byte(`"msg":"Shutting down with code`)):
			completed = true
		}
		if len(recent) == 60 {
			copy(recent, recent[1:])
			recent = recent[:59]
		}
		recent = append(recent, line)
	}
	return out
}

// mlErrNames counts the errors operations ended with, by name, in [from, to].
func mlErrNames(raw []byte, from, to float64) map[string]int {
	out := map[string]int{}
	key := []byte(`"errName":"`)
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		line := raw
		if nl >= 0 {
			line, raw = raw[:nl], raw[nl+1:]
		} else {
			raw = nil
		}
		i := bytes.Index(line, key)
		if i < 0 {
			continue
		}
		t := mlLineTime(line)
		if t < from || t > to {
			continue
		}
		rest := line[i+len(key):]
		if j := bytes.IndexByte(rest, '"'); j > 0 && j < 80 {
			out[string(rest[:j])]++
		}
	}
	return out
}

// mdLogRaw is a process's log as it was read, or nil.
func (ws *mdWorkspace) logRaw(n *mdNode) []byte {
	if ws.LogBundle == "" || n.LogSrc < 0 {
		return nil
	}
	rec := lsGet(ws.LogBundle)
	if rec == nil {
		return nil
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.raw[n.LogSrc]
}

// mdLogJoin adds what each process's log says to the findings about it.
func mdLogJoin(ws *mdWorkspace, fs []fdFinding) {
	starts := map[string][]mlStart{}
	for i := range fs {
		f := &fs[i]
		if _, st := mlStatementRules[f.Rule]; f.Rule != "restart" && f.Rule != "errors" && !st {
			continue
		}
		var node *mdNode
		for k := range ws.Nodes {
			if ws.Nodes[k].Label == f.Node {
				node = &ws.Nodes[k]
			}
		}
		if node == nil {
			continue
		}
		if _, st := mlStatementRules[f.Rule]; st {
			mlStatementJoin(ws, node, f)
			continue
		}
		raw := ws.logRaw(node)
		if raw == nil {
			continue
		}
		switch f.Rule {
		case "restart":
			ss, ok := starts[node.Key]
			if !ok {
				ss = mlStarts(raw)
				starts[node.Key] = ss
			}
			for _, s := range ss {
				if s.At < f.From-5 || s.At > f.To+5 || s.LastBefore == 0 {
					continue
				}
				down := s.At - s.LastBefore
				switch {
				case s.Clean:
					how := "an orderly shutdown"
					if s.Signal != "" {
						how += " (" + s.Signal + ")"
					}
					f.Title = "mongod was shut down at " + fgClock(s.LastBefore) + " and started again at " + fgClock(s.At) + " (" + fgDur(down) + " down)"
					f.Detail = "Its log shows " + how + ", the last line at " + fgClock(s.LastBefore) + ", and a new process at " + fgClock(s.At) + ". Somebody or something stopped it on purpose."
				case s.AskedAt > 0:
					what := "asked to stop"
					if s.Signal != "" {
						what += " (" + s.Signal + ")"
					}
					f.Title = "mongod was " + what + " at " + fgClock(s.AskedAt) + ", killed before it finished shutting down, and started again at " + fgClock(s.At)
					f.Detail = "Its log shows the request to stop at " + fgClock(s.AskedAt) + " and its shutdown under way, but never complete: the last line is at " + fgClock(s.LastBefore) + ", and the next start found an unclean shutdown. A service manager kills a process whose shutdown outlasts its stop timeout (TimeoutStopSec for systemd); a member stepping down and waiting for its secondaries can take that long."
					s.LastBefore = s.AskedAt
				case s.Fatal:
					f.Title = "mongod crashed at " + fgClock(s.LastBefore) + " and was started again at " + fgClock(s.At) + " (" + fgDur(down) + " down)"
					f.Detail = "Its log ends with a fatal assertion at " + fgClock(s.LastBefore) + ": the server stopped itself. The lines just before " + fgClock(s.LastBefore) + " in the Logs tab say what it could not continue from."
				default:
					// Killed mid-work, it wrote nothing at the end: the last thing it is
					// known to have done, in its log or its samples, is the earliest it
					// can have died.
					last := s.LastBefore
					if f.From > last && f.From < s.At {
						last = f.From
					}
					f.Title = "mongod was killed shortly after " + fgClock(last) + " and started again at " + fgClock(s.At) + " (about " + fgDur(s.At-last) + " down)"
					f.Detail = "Its log stops in the middle of ordinary work at " + fgClock(s.LastBefore) + ", with no shutdown line and no assertion, and the next line is a new process at " + fgClock(s.At) + ". A process that ends without a word was killed from outside: kill -9, or the kernel's OOM killer. When exactly is not recorded by the process itself; the other members' loss of contact with it is the closest witness."
					s.LastBefore = last
				}
				f.From = s.LastBefore
				f.Confidence = "measured"
				break
			}
		case "errors":
			names := mlErrNames(raw, f.From, f.To)
			if len(names) == 0 {
				continue
			}
			type kv struct {
				n string
				c int
			}
			var top []kv
			for n, c := range names {
				top = append(top, kv{n, c})
			}
			sort.Slice(top, func(a, b int) bool { return top[a].c > top[b].c })
			var parts []string
			for k, t := range top {
				if k == 4 {
					break
				}
				parts = append(parts, fmt.Sprintf("%s ×%d", t.n, t.c))
			}
			f.Detail = strings.TrimSpace(f.Detail + " The log names the slow ones among them: " + strings.Join(parts, ", ") + ".")
		}
	}
}

// ---------------------------------------------------------------------------------------
// Elections and rollbacks.
//
// The metrics show a term rising and a state changing. Why a member stood for election,
// why a primary stepped down, and what a rollback undid are lines of the log; a rollback
// that takes under a second may not be in the metrics at all.

// mlReplLine is one line about an election or a rollback.
type mlReplLine struct {
	T    float64
	Kind string // stand | stepdown | rollback | fsynclock | fsyncunlock
	Why  string // for stand and stepdown, in words that finish "because …"
	// For a rollback.
	First, Last       float64 // the wall-clock span of the writes undone
	Entries           int
	Counts            map[string]int
	Namespaces        []string
	Dir, Source       string
	ShardIdentityGone bool
}

func mlDate(raw json.RawMessage) float64 {
	var d struct {
		Date string `json:"$date"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Date == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, d.Date)
	if err != nil {
		return 0
	}
	return float64(t.UnixNano()) / 1e9
}

// mlRepl reads the election and rollback lines of a log.
func mlRepl(raw []byte) []mlReplLine {
	var out []mlReplLine
	has := bytes.Contains
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		line := raw
		if nl >= 0 {
			line, raw = raw[:nl], raw[nl+1:]
		} else {
			raw = nil
		}
		switch {
		case has(line, []byte(`"msg":"Starting an election`)):
			l := mlReplLine{T: mlLineTime(line), Kind: "stand"}
			switch {
			case has(line, []byte("priority takeover")):
				l.Why = "it has the highest priority in the set and takes the primary role back once it has caught up (a priority takeover)"
			case has(line, []byte("catchup takeover")):
				l.Why = "it was ahead of the member that had just been elected (a catch-up takeover)"
			case has(line, []byte("no PRIMARY in election timeout")):
				l.Why = "it had heard from no primary for the whole election timeout"
			case has(line, []byte("step up")):
				l.Why = "it was asked to, by replSetStepUp or by a primary that was stepping down"
			}
			out = append(out, l)
		case has(line, []byte(`"msg":"Stepping down from primary`)), has(line, []byte(`relinquishing primary`)), has(line, []byte(`"msg":"Attempting to step down in response to replSetStepDown`)):
			l := mlReplLine{T: mlLineTime(line), Kind: "stepdown"}
			switch {
			case has(line, []byte("new term has begun")):
				l.Why = "another member had been elected in a newer term: this one had been out of touch (stopped, frozen or cut off) long enough for the others to elect without it, and stepped down when it heard"
			case has(line, []byte("replSetStepDown")):
				l.Why = "it was asked to, by a replSetStepDown command"
			case has(line, []byte("relinquishing primary")):
				l.Why = "it could no longer see a majority of the set"
			}
			out = append(out, l)
		case has(line, []byte(`instance is locked, blocking all writes`)):
			out = append(out, mlReplLine{T: mlLineTime(line), Kind: "fsynclock"})
		case has(line, []byte(`"msg":"fsyncUnlock complete`)):
			out = append(out, mlReplLine{T: mlLineTime(line), Kind: "fsyncunlock"})
		case has(line, []byte(`"id":21612,`)):
			var rec struct {
				Attr struct {
					Start      json.RawMessage `json:"startTime"`
					Source     string          `json:"syncSource"`
					Dir        string          `json:"rollbackDataFileDirectory"`
					First      json.RawMessage `json:"firstOpWallClockTimeAfterCommonPoint"`
					Last       json.RawMessage `json:"lastWallClockTimeRolledBack"`
					Namespaces []string        `json:"affectedNamespaces"`
					Counts     map[string]int  `json:"rollbackCommandCounts"`
					Entries    int             `json:"totalEntriesRolledBackIncludingNoops"`
					Shard      bool            `json:"shardIdentityRolledBack"`
				} `json:"attr"`
			}
			if json.Unmarshal(line, &rec) != nil {
				continue
			}
			l := mlReplLine{T: mlDate(rec.Attr.Start), Kind: "rollback", First: mlDate(rec.Attr.First), Last: mlDate(rec.Attr.Last), Entries: rec.Attr.Entries,
				Counts: rec.Attr.Counts, Namespaces: rec.Attr.Namespaces, Dir: rec.Attr.Dir, Source: rec.Attr.Source, ShardIdentityGone: rec.Attr.Shard}
			if l.T == 0 {
				l.T = mlLineTime(line)
			}
			out = append(out, l)
		}
	}
	return out
}

func mlPlural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// mlRollback is the finding for one rollback.
func mlRollback(label string, l mlReplLine) fdFinding {
	var kinds []string
	total := 0
	for _, k := range []string{"insert", "update", "delete"} {
		if c := l.Counts[k]; c > 0 {
			kinds = append(kinds, mlPlural(c, k))
			total += c
		}
	}
	for k, c := range l.Counts {
		if k != "insert" && k != "update" && k != "delete" && c > 0 {
			kinds = append(kinds, mlPlural(c, k))
			total += c
		}
	}
	sort.Strings(kinds[min(len(kinds), 3):])
	if total == 0 {
		total = l.Entries
	}
	f := fdFinding{Rule: "rollback", Level: "crit", Scope: "set", Node: label, From: l.T, To: l.T + 1, Breach: 1, Confidence: "measured",
		Title: label + " rolled back " + mlPlural(total, "write") + " when it rejoined at " + fgClock(l.T)}
	if total == 0 {
		f.Level = "warn"
		f.Title = label + " went through a rollback at " + fgClock(l.T) + " that undid nothing"
	}
	d := "It had been primary and had taken writes the other members never received"
	if l.First > 0 && l.Last >= l.First {
		d += ", written between " + fgClock(l.First) + " and " + fgClock(l.Last)
	}
	d += ". When it came back and found another primary it undid them to match"
	if l.Source != "" {
		d += " " + l.Source
	}
	d += "."
	if len(kinds) > 0 {
		d += " Undone: " + strings.Join(kinds, ", ")
		if len(l.Namespaces) > 0 {
			ns := l.Namespaces
			more := ""
			if len(ns) > 4 {
				more = fmt.Sprintf(" and %d more", len(ns)-4)
				ns = ns[:4]
			}
			d += ", in " + strings.Join(ns, ", ") + more
		}
		d += "."
	}
	d += " A write acknowledged with w: 1 in that stretch was acknowledged and is gone from the set; a write that asked for w: majority was never acknowledged."
	if l.ShardIdentityGone {
		d += " The shard identity document was among what was rolled back: this member no longer knows which shard it is."
	}
	f.Detail = d
	dir := l.Dir
	if dir == "" {
		dir = "the rollback directory under its dbPath"
	}
	f.Action = "The documents it removed are kept as BSON under " + dir + " on " + label + ", one directory per collection: bsondump reads them, and whether to apply them again is the application's decision. Writes that must survive the loss of a primary need w: majority."
	return f
}

// mlReplJoin adds what the logs say of elections and rollbacks to the findings: a reason
// on each election, and a finding for each rollback.
func mlReplJoin(ws *mdWorkspace, fs []fdFinding, from, to float64) ([]fdFinding, []fdEvent) {
	var evs []fdEvent
	lines := map[string][]mlReplLine{}
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if raw := ws.logRaw(n); raw != nil {
			lines[n.Label] = mlRepl(mlWindow(raw, from-30, to+30))
		}
	}
	if len(lines) == 0 {
		return fs, nil
	}
	for i := range fs {
		f := &fs[i]
		if f.Rule != "election" {
			continue
		}
		who, kind := "", ""
		if strings.Contains(f.Title, " was elected primary") {
			who, kind = strings.SplitN(f.Title, " was elected primary", 2)[0], "stand"
		} else if strings.Contains(f.Title, " stopped being primary") {
			who, kind = strings.SplitN(f.Title, " stopped being primary", 2)[0], "stepdown"
		}
		if who == "" {
			continue
		}
		// The moment is the one the title gives: a finding several members saw spans
		// all their sightings.
		at := f.From + 12
		if kind == "stepdown" {
			at = f.From + 5
		}
		if m := mlTitleTime.FindStringSubmatch(f.Title); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				at = v
			}
		}
		for _, l := range lines[who] {
			if l.Kind == kind && l.Why != "" && math.Abs(l.T-at) <= 15 && !strings.Contains(f.Detail, "The election was called because") {
				verb := "stood for election"
				if kind == "stepdown" {
					verb = "stepped down"
				}
				f.Detail = strings.TrimSpace(f.Detail + " Its log says why it " + verb + ": " + l.Why + ".")
				f.Confidence = "measured"
				break
			}
		}
	}
	// A member that fell behind while it was locked against writes: a backup's fsyncLock.
	for i := range fs {
		f := &fs[i]
		if f.Rule != "lag" {
			continue
		}
		locked, unlocked := 0.0, 0.0
		for _, l := range lines[f.Subject] {
			switch {
			case l.Kind == "fsynclock" && l.T >= f.From-120 && l.T <= f.To && locked == 0:
				locked = l.T
			case l.Kind == "fsyncunlock" && locked > 0 && l.T >= locked && unlocked == 0:
				unlocked = l.T
			}
		}
		if locked == 0 {
			continue
		}
		why := " Its log says why: it was locked against writes with fsyncLock at " + fgClock(locked)
		if unlocked > 0 {
			why += " and unlocked at " + fgClock(unlocked)
		} else {
			why += " and its log has no unlock after it"
		}
		why += ". A locked member goes on receiving the oplog and cannot apply it."
		f.Detail = strings.TrimSpace(f.Detail + why)
		f.Action = "fsyncLock is what a file-system snapshot or a copy of the data files takes. If a backup did this, the lag is its price and ends with fsyncUnlock; if nothing was meant to, db.currentOp() on " + f.Subject + " shows fsyncLock: true until somebody runs db.fsyncUnlock()."
		f.Confidence = "measured"
		if f.Level == "crit" && unlocked > 0 {
			// Asked for, and ended: something to know, not an emergency.
			f.Level = "warn"
		}
		// The same lock seen from the member's own side: its writers waited for the
		// global lock. That is the cause, and the lag is under it.
		for j := range fs {
			g := &fs[j]
			if g.Rule != "locks" || (g.Node != f.Subject && !mlHas(g.Witnesses, f.Subject)) || !mdOverlap(g, f, 60) {
				continue
			}
			if !strings.Contains(g.Detail, "fsyncLock") {
				g.Detail = strings.TrimSpace(g.Detail + why)
				g.Action = f.Action
				g.Confidence = "measured"
			}
			if g.Cause != f.ID {
				f.Cause = g.ID
			}
			break
		}
	}
	for label, ls := range lines {
		for _, l := range ls {
			if l.Kind != "rollback" || l.T < from || l.T > to {
				continue
			}
			nf := mlRollback(label, l)
			// The metrics may have caught the state as well; the log's account replaces it.
			merged := false
			for i := range fs {
				if fs[i].Rule == "state" && fs[i].Node == label && strings.Contains(fs[i].Title, "ROLLBACK") && math.Abs(fs[i].From-l.T) < 15 {
					nf.ID, nf.Cause, nf.Evidence = fs[i].ID, fs[i].Cause, fs[i].Evidence
					fs[i] = nf
					merged = true
				}
			}
			if !merged {
				nf.ID = "log:" + label + ":rollback:" + strconv.FormatInt(int64(l.T), 10)
				nf.Evidence = []fdRef{refVal("state of "+label, "replSetGetStatus.myState", "")}
				// What took it out of the set is the cause: its own restart or stall, the
				// nearest before.
				best := -1
				for i := range fs {
					g := &fs[i]
					if (g.Rule == "restart" || g.Rule == "stall") && (g.Node == label || mlHas(g.Witnesses, label)) && g.From <= l.T && l.T-g.To < 600 {
						if best < 0 || g.From > fs[best].From || (g.Rule == "restart" && fs[best].Rule == "stall" && math.Abs(g.From-fs[best].From) < 120) {
							best = i
						}
					}
				}
				if best >= 0 {
					nf.Cause = fs[best].ID
				}
				fs = append(fs, nf)
			}
			evs = append(evs, fdEvent{T: l.T, Kind: "rollback", Level: nf.Level, Scope: "set", Node: label, Title: "Rolled back", Detail: nf.Title})
		}
	}
	return fs, evs
}

var mlTitleTime = regexp.MustCompile(`\{\{t:([0-9.]+)\}\}`)

func mlHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------------------
// Does a log belong to its capture?

// mlIdent is what a log says about the process that wrote it.
type mlIdent struct {
	Host, DBPath, ReplSet string
	Port                  int
	First, Last           float64
}

// mlIdentity reads a log's own account of its process: the first start line's host,
// port and data directory, the set from its options, and the span of its lines.
func mlIdentity(raw []byte) mlIdent {
	var id mlIdent
	start := []byte(`"id":4615611,`)
	opts := []byte(`"id":21951,`)
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		if t := mlLineTime(line); t > 0 {
			if id.First == 0 {
				id.First = t
			}
			id.Last = t
		}
		switch {
		case id.Host == "" && bytes.Contains(line, start):
			var r struct {
				Attr struct {
					Host   string `json:"host"`
					Port   int    `json:"port"`
					DBPath string `json:"dbPath"`
				} `json:"attr"`
			}
			if json.Unmarshal(line, &r) == nil {
				id.Host, id.Port, id.DBPath = r.Attr.Host, r.Attr.Port, r.Attr.DBPath
			}
		case id.ReplSet == "" && bytes.Contains(line, opts):
			var r struct {
				Attr struct {
					Options struct {
						Replication struct {
							Name string `json:"replSetName"`
							Set  string `json:"replSet"`
						} `json:"replication"`
					} `json:"options"`
				} `json:"attr"`
			}
			if json.Unmarshal(line, &r) == nil {
				id.ReplSet = r.Attr.Options.Replication.Name
				if id.ReplSet == "" {
					id.ReplSet = r.Attr.Options.Replication.Set
				}
			}
		}
	}
	return id
}

func mlShortHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if i := strings.IndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	return h
}

// mlCheckLog compares what a log says of its process with what the capture beside it
// says. refuse is true when they name different processes outright (another host, or
// another port on it); note says what did not match, or is empty.
func mlCheckLog(label string, meta map[string]string, cFrom, cTo float64, raw []byte) (note string, refuse bool) {
	id := mlIdentity(raw)
	var diff []string
	if id.Host != "" && meta["host"] != "" && mlShortHost(id.Host) != mlShortHost(meta["host"]) {
		diff = append(diff, "host "+id.Host+" against "+meta["host"])
		refuse = true
	}
	if id.Port > 0 && meta["port"] != "" && strconv.Itoa(id.Port) != meta["port"] {
		diff = append(diff, "port "+strconv.Itoa(id.Port)+" against "+meta["port"])
		refuse = refuse || len(diff) > 0
	}
	if id.ReplSet != "" && meta["replSet"] != "" && id.ReplSet != meta["replSet"] {
		diff = append(diff, "replica set "+id.ReplSet+" against "+meta["replSet"])
		refuse = true
	}
	if len(diff) > 0 {
		return "The log given with " + label + " says it was written by another process than its diagnostic data (" + strings.Join(diff, "; ") + "). It is kept in the Logs tab and not read into " + label + "'s findings.", refuse
	}
	if id.First > 0 && cTo > cFrom && (id.Last < cFrom-3600 || id.First > cTo+3600) {
		return "The log given with " + label + " covers " + fgDay(id.First) + " to " + fgClock(id.Last) + " and its diagnostic data " + fgDay(cFrom) + " to " + fgClock(cTo) + ": they do not overlap, so the log says nothing about what the data shows.", false
	}
	return "", false
}

// ---------------------------------------------------------------------------------------
// A process that stopped and did not come back.

// mlEnd reads how a log ends: the time of its last line and whether the lines before it
// are a shutdown (and by which signal) or a fatal assertion. A log that just stops was
// killed.
func mlEnd(raw []byte) (last float64, clean bool, signal string, fatal bool) {
	tail := raw
	if len(tail) > 64<<10 {
		tail = tail[len(tail)-64<<10:]
	}
	lines := bytes.Split(tail, []byte("\n"))
	for k := len(lines) - 1; k >= 0 && k >= len(lines)-60; k-- {
		l := lines[k]
		lt := mlLineTime(l)
		if lt == 0 {
			continue
		}
		if last == 0 {
			last = lt
		}
		switch {
		case bytes.Contains(l, []byte(`shutdown complete`)) || bytes.Contains(l, []byte(`"msg":"Shutting down`)) || bytes.Contains(l, []byte(`Shutdown: `)):
			clean = true
		case bytes.Contains(l, []byte(`Received signal`)):
			clean = true
			if i := bytes.Index(l, []byte(`"signalName":"`)); i >= 0 {
				rest := l[i+14:]
				if j := bytes.IndexByte(rest, '"'); j > 0 && j < 40 {
					signal = string(rest[:j])
				}
			}
		case bytes.Contains(l, []byte(`"s":"F"`)):
			fatal = true
		}
	}
	return last, clean, signal, fatal
}

// mdStopped finds the processes whose capture ends well before the others' and does not
// start again: they stopped, and their logs say how.
func mdStopped(ws *mdWorkspace, from, to float64) []fdFinding {
	var out []fdFinding
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		a := n.Anatomy
		if a == nil || n.Capture == "" {
			continue
		}
		// It ended inside the window, and a minute or more before the workspace did.
		if a.To < from || a.To > to || ws.To-a.To < 60 {
			continue
		}
		f := fdFinding{ID: "stopped-" + n.Key, Rule: "stopped", Level: "crit", Scope: "process", Node: n.Label, From: a.To, To: math.Min(to, ws.To),
			Confidence: "derived", Evidence: []fdRef{{Label: "seconds between samples", Expr: "gap()", Unit: "s"}}}
		f.Breach = f.To - f.From
		f.Title = n.Label + " stopped at " + fgClock(a.To) + " and was not running again by the end of the capture"
		f.Detail = "Its diagnostic data ends at " + fgClock(a.To) + ", " + fgDur(ws.To-a.To) + " before the others'."
		if raw := ws.logRaw(n); raw != nil {
			last, clean, sig, fatal := mlEnd(raw)
			switch {
			case last > 0 && last < a.To-120:
				// The log ended long before the data: not the same story.
			case clean:
				how := "an orderly shutdown"
				if sig != "" {
					how += " (" + sig + ")"
				}
				f.Title = "mongod on " + n.Label + " was shut down at " + fgClock(last) + " and not started again"
				f.Detail += " Its log ends with " + how + ": somebody or something stopped it on purpose."
				f.Level = "warn"
				f.Confidence = "measured"
			case fatal:
				f.Title = "mongod on " + n.Label + " crashed at " + fgClock(last) + " and was not started again"
				f.Detail += " Its log ends with a fatal assertion: the lines before it say what it could not continue from."
				f.Confidence = "measured"
			case last > 0:
				f.Title = "mongod on " + n.Label + " was killed shortly after " + fgClock(math.Max(last, a.To)) + " and was not started again"
				f.Detail += " Its log stops in the middle of ordinary work at " + fgClock(last) + ", with no shutdown line: it was killed from outside, by kill -9 or by an out-of-memory killer. When the host still had memory, the killer was a limit of its own: a container's or cgroup's memory limit, which mongod does not see and sizes its cache past (dmesg on the host names it: \"Memory cgroup out of memory\")."
				f.Confidence = "measured"
			}
		}
		f.Action = "Start it again (systemctl start mongod), and before that find out why it stopped: the log's last lines, the kernel log (dmesg, journalctl -k) and the service manager (systemctl status mongod). A service that is not restarted on failure (Restart=no) leaves the member down until somebody notices."
		out = append(out, f)
	}
	return out
}
