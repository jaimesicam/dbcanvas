package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// k8sloglines.go: what one line of a container's log says: its level, its own time, its message
// and fields when it is structured, and what Log Summary's catalogue calls it.

type k8sLogField struct {
	K string `json:"k"`
	V string `json:"v"`
}

type k8sLogJSON struct {
	Message string        `json:"message"`
	Fields  []k8sLogField `json:"fields"`
}

type k8sLogReading struct {
	Label   string `json:"label"`
	Meaning string `json:"meaning,omitempty"`
}

// k8sLogRow is one row of the stream: a log line, a Kubernetes event or a change of the board.
type k8sLogRow struct {
	ID      string         `json:"id"`
	T       float64        `json:"t"` // ms
	Src     string         `json:"src"`
	Kind    string         `json:"kind"` // log | event | change
	Level   string         `json:"level"`
	Text    string         `json:"text"`
	JSON    *k8sLogJSON    `json:"json,omitempty"`
	Read    *k8sLogReading `json:"read,omitempty"`
	UID     string         `json:"uid,omitempty"`
	ObjKind string         `json:"objKind,omitempty"`
	NS      string         `json:"ns,omitempty"`
	Name    string         `json:"name,omitempty"`
	Seq     int64          `json:"seq,omitempty"`
	Op      string         `json:"op,omitempty"`
	Until   int64          `json:"until,omitempty"`
	Reason  string         `json:"reason,omitempty"`
	Count   int            `json:"count,omitempty"`
	First   int64          `json:"first,omitempty"`
	Approx  bool           `json:"approx,omitempty"`
	Cut     bool           `json:"cut,omitempty"`

	ns   int64 // the same time in nanoseconds
	n    int   // its place in its source
	own  int64 // the time the line itself carries, ns
	done bool  // k8sFillLines has been over it
}

const (
	k8sLevelError = "error"
	k8sLevelWarn  = "warn"
	k8sLevelInfo  = "info"
	k8sLevelDebug = "debug"
)

var k8sLevelRank = map[string]int{k8sLevelDebug: 0, k8sLevelInfo: 1, k8sLevelWarn: 2, k8sLevelError: 3}

// k8sLevelWord turns any program's word for a level into one of four; "" when it is none.
func k8sLevelWord(w string) string {
	switch strings.ToLower(strings.Trim(w, " []:<>")) {
	case "error", "err", "fatal", "panic", "dpanic", "critical", "crit", "alert", "emerg", "severe", "f", "e":
		return k8sLevelError
	case "warn", "warning", "w":
		return k8sLevelWarn
	case "info", "note", "notice", "log", "system", "i":
		return k8sLevelInfo
	case "debug", "trace", "verbose", "d", "d1", "d2", "d3", "d4", "d5", "debug1", "debug2", "debug3", "debug4", "debug5":
		return k8sLevelDebug
	}
	return ""
}

// ---------------------------------------------------------------- masking

var (
	k8sLogSecret = regexp.MustCompile(`(?i)([\w.\-]*(?:password|passwd|secret_?key|access_?key(?:_?id)?|private_?key|api_?key|token)\\?["']?\s*[=:]\s*\\?["']?)([^\s"'\\,;&(){}\[\]]+)`)
	k8sLogIdent  = regexp.MustCompile(`(?i)(IDENTIFIED\s+(?:WITH\s+\S+\s+)?(?:BY|AS)\s+)'[^']*'`)
	k8sLogBearer = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._\-]{16,}`)
)

// k8sMaskLine masks a line of a log: what k8sMaskText does for an object's text, and a password
// anywhere in the line. "using password: YES" says whether there was one, and stays.
func k8sMaskLine(s string) string {
	if !strings.ContainsAny(s, "=:'") && !strings.Contains(s, "earer") {
		return s
	}
	low := k8sLower(s)
	if k8sHasAny(low, k8sLogHints) {
		s = k8sMaskLogSecrets(s)
	}
	if strings.Contains(low, "identified") {
		s = k8sLogIdent.ReplaceAllString(s, "${1}'"+k8sMasked+"'")
	}
	if strings.Contains(low, "bearer") {
		s = k8sLogBearer.ReplaceAllString(s, "${1}"+k8sMasked)
	}
	return k8sMaskText(s)
}

var (
	k8sLogHints = []string{"password", "passwd", "secret", "access", "private", "api", "token"}
	k8sLogHere  = regexp.MustCompile("^" + strings.Replace(k8sLogSecret.String(), "(?i)", "(?i:", 1) + ")")
	k8sLogName  = k8sCharSet(true, ".-")
)

// k8sMaskLogSecrets masks what k8sLogSecret finds, but for a value that says nothing.
func k8sMaskLogSecrets(s string) string {
	keep := func(v string) bool {
		switch strings.ToLower(strings.Trim(v, "*.")) {
		case "", "yes", "no", "true", "false", "null", "nil", "none":
			return true
		}
		return false
	}
	jump := k8sJumpIn(s, k8sLogHints)
	if jump == nil {
		return k8sLogSecret.ReplaceAllStringFunc(s, func(m string) string {
			p := k8sLogSecret.FindStringSubmatch(m)
			if keep(p[2]) {
				return m
			}
			return p[1] + k8sMasked
		})
	}
	var out strings.Builder
	done := 0
	for pos := 0; pos < len(s); {
		m := jump.find(k8sLogHere, &k8sLogName, nil, pos)
		if m == nil {
			break
		}
		if from, to := pos+m[4], pos+m[5]; !keep(s[from:to]) {
			out.WriteString(s[done:from])
			out.WriteString(k8sMasked)
			done = to
		}
		pos += m[1]
	}
	return out.String() + s[done:]
}

// ---------------------------------------------------------------- structure

// k8sOrderedJSON reads an object's keys in the order they were written.
func k8sOrderedJSON(s string) (keys []string, vals []json.RawMessage, ok bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil, false
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, nil, false
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, nil, false
		}
		keys, vals = append(keys, k.(string)), append(vals, v)
	}
	if _, err := dec.Token(); err != nil {
		return nil, nil, false
	}
	return keys, vals, true
}

// k8sJSONText is a value as text: a string without its quotes, anything else as compact JSON.
func k8sJSONText(v json.RawMessage) string {
	var s string
	if len(v) > 0 && v[0] == '"' && json.Unmarshal(v, &s) == nil {
		return s
	}
	return string(v)
}

type k8sLineRead struct {
	level string
	json  *k8sLogJSON
	inner string
}

var (
	k8sZapLine   = regexp.MustCompile(`^\S*\d{4}-?\d\d-?\d\dT\S+\t(DEBUG|INFO|WARN|ERROR|DPANIC|PANIC|FATAL)\t(.*)$`)
	k8sKlogLine  = regexp.MustCompile(`^([IWEF])\d{4} \d\d:\d\d:\d\d\.\d+\s+\d+ ([^ \]]+)\] ?(.*)$`)
	k8sLevelSeen = regexp.MustCompile(`(?:^|[\s\[(<])(TRACE|DEBUG\d?|VERBOSE|INFO|NOTICE|NOTE|Note|LOG|SYSTEM|System|WARNING|Warning|WARN|ERROR|Error|CRITICAL|CRIT|ALERT|EMERG|FATAL|PANIC|SEVERE)(?:[\]:\s)>]|$)`)
	k8sValkeyLv  = regexp.MustCompile(`^\d+:[A-Z] \d{1,2} \w{3} \d{4} [\d:.]+ ([*#\-.]) `)
	k8sLeadError = regexp.MustCompile(`(?i)^(error|fatal|panic|exception|traceback|segmentation fault|goroutine \d+)\b`)
	k8sLeadWarn  = regexp.MustCompile(`(?i)^warn(ing)?\b`)
	k8sPGMore    = regexp.MustCompile(`(?:^|\s)(?:DETAIL|HINT|STATEMENT|CONTEXT|QUERY): `)
)

// k8sReadLine reads one line. An empty level means the line names none.
func k8sReadLine(s string) k8sLineRead {
	t := strings.TrimSpace(s)
	if strings.HasPrefix(t, "{") {
		if r, ok := k8sReadJSONLine(t); ok {
			return r
		}
	}
	r := k8sLineRead{inner: s}
	if m := k8sZapLine.FindStringSubmatch(s); m != nil {
		r.level = k8sLevelWord(m[1])
		parts := strings.Split(m[2], "\t")
		j := &k8sLogJSON{Fields: []k8sLogField{}}
		if last := parts[len(parts)-1]; len(parts) > 1 && strings.HasPrefix(last, "{") {
			if keys, vals, ok := k8sOrderedJSON(last); ok {
				parts = parts[:len(parts)-1]
				j.Fields = k8sFieldsOf(keys, vals)
			}
		}
		j.Message = parts[len(parts)-1]
		if len(parts) > 1 {
			j.Fields = append([]k8sLogField{{"logger", strings.Join(parts[:len(parts)-1], " ")}}, j.Fields...)
		}
		r.json = j
		return r
	}
	if m := k8sKlogLine.FindStringSubmatch(s); m != nil {
		r.level = k8sLevelWord(m[1])
		j := &k8sLogJSON{Message: m[3], Fields: []k8sLogField{{"caller", m[2]}}}
		if strings.HasPrefix(m[3], `"`) {
			if q, err := strconv.QuotedPrefix(m[3]); err == nil {
				if msg, err := strconv.Unquote(q); err == nil {
					j.Message = msg
					j.Fields = append(k8sLogfmt(m[3][len(q):]), j.Fields...)
				}
			}
		}
		r.json = j
		return r
	}
	if strings.Contains(s, "level=") && (strings.Contains(s, "msg=") || strings.Contains(s, "message=")) {
		if f := k8sLogfmt(s); len(f) > 1 {
			j := &k8sLogJSON{Fields: []k8sLogField{}}
			for _, x := range f {
				switch strings.ToLower(x.K) {
				case "level":
					r.level = k8sLevelWord(x.V)
				case "msg", "message":
					j.Message = x.V
				case "time", "ts":
				default:
					j.Fields = append(j.Fields, x)
				}
			}
			r.json = j
			return r
		}
	}
	head := s
	if len(head) > 160 {
		head = head[:160]
	}
	if m := k8sLevelSeen.FindStringSubmatch(head); m != nil {
		r.level = k8sLevelWord(m[1])
	} else if m := k8sValkeyLv.FindStringSubmatch(head); m != nil {
		r.level = map[string]string{"#": k8sLevelWarn, "*": k8sLevelInfo, "-": k8sLevelInfo, ".": k8sLevelDebug}[m[1]]
	} else if k8sLeadError.MatchString(t) {
		r.level = k8sLevelError
	} else if k8sLeadWarn.MatchString(t) {
		r.level = k8sLevelWarn
	}
	return r
}

// k8sLogfmt splits key=value pairs, quoted values included.
func k8sLogfmt(s string) []k8sLogField {
	out := []k8sLogField{}
	for {
		s = strings.TrimLeft(s, " \t")
		k, rest, ok := strings.Cut(s, "=")
		if !ok || k == "" || strings.ContainsAny(k, " \t\"") {
			return out
		}
		v := rest
		if strings.HasPrefix(rest, `"`) {
			q, err := strconv.QuotedPrefix(rest)
			if err != nil {
				return out
			}
			v, _ = strconv.Unquote(q)
			s = rest[len(q):]
		} else {
			v, s, _ = strings.Cut(rest, " ")
		}
		out = append(out, k8sLogField{k, v})
	}
}

func k8sFieldsOf(keys []string, vals []json.RawMessage) []k8sLogField {
	out := []k8sLogField{}
	for i, k := range keys {
		v := k8sJSONText(vals[i])
		if v == "" || v == "null" {
			continue
		}
		// An error is what a reader looks for first.
		if k == "error" || k == "err" {
			out = append([]k8sLogField{{k, v}}, out...)
		} else {
			out = append(out, k8sLogField{k, v})
		}
	}
	return out
}

func k8sReadJSONLine(t string) (k8sLineRead, bool) {
	keys, vals, ok := k8sOrderedJSON(t)
	if !ok || len(keys) == 0 {
		return k8sLineRead{}, false
	}
	at := map[string]int{}
	for i, k := range keys {
		at[k] = i
	}
	has := func(k string) bool { _, ok := at[k]; return ok }
	r := k8sLineRead{inner: t, json: &k8sLogJSON{Fields: []k8sLogField{}}}

	// The log collector's envelope: {"log": "<the line>", "file": "…"}.
	if has("log") && has("file") {
		in := k8sReadLine(strings.TrimRight(k8sJSONText(vals[at["log"]]), "\n"))
		if in.json == nil {
			in.json = &k8sLogJSON{Message: in.inner, Fields: []k8sLogField{}}
		}
		in.json.Fields = append(in.json.Fields, k8sLogField{"file", k8sJSONText(vals[at["file"]])})
		return in, true
	}
	mongo := has("t") && has("s") && has("c") && has("msg")
	var restK []string
	var restV []json.RawMessage
	for i, k := range keys {
		switch {
		case r.json.Message == "" && (k == "msg" || k == "message" || k == "MESSAGE" || (k == "M" && has("L"))):
			r.json.Message = k8sJSONText(vals[i])
		case r.level == "" && (k == "level" || k == "severity" || k == "lvl" || k == "L" || (k == "s" && mongo)):
			if r.level = k8sLevelWord(k8sJSONText(vals[i])); r.level == "" {
				restK, restV = append(restK, k), append(restV, vals[i])
			}
		case k == "ts" || k == "time" || k == "timestamp" || k == "@timestamp" || (k == "T" && has("L")) || (k == "t" && mongo):
		case k == "attr" && mongo:
			if ak, av, ok := k8sOrderedJSON(string(vals[i])); ok {
				restK, restV = append(restK, ak...), append(restV, av...)
			}
		case k == "record" && len(vals[i]) > 0 && vals[i][0] == '{':
			// CloudNativePG wraps PostgreSQL's own line in one of its own.
			rk, rv, ok := k8sOrderedJSON(string(vals[i]))
			if !ok {
				break
			}
			for n, k := range rk {
				switch v := k8sJSONText(rv[n]); k {
				case "message":
					r.json.Message = v
				case "error_severity":
					if l := k8sLevelWord(v); l != "" {
						r.level = l
					}
				case "log_time", "session_start_time":
				default:
					restK, restV = append(restK, k), append(restV, rv[n])
				}
			}
		default:
			restK, restV = append(restK, k), append(restV, vals[i])
		}
	}
	r.json.Fields = k8sFieldsOf(restK, restV)
	if r.json.Message == "record" && has("record") {
		r.json.Message = ""
	}
	if r.json.Message == "" {
		// MetalLB and others put the event under a key of their own; the first field stands in.
		for i, f := range r.json.Fields {
			if f.K != "caller" && f.K != "level" {
				r.json.Message = f.V
				r.json.Fields = append(r.json.Fields[:i:i], r.json.Fields[i+1:]...)
				break
			}
		}
	}
	return r, true
}

// ---------------------------------------------------------------- a line's own time

var (
	k8sStampISO  = regexp.MustCompile(`^[\["]?(\d{4})[-/](\d\d)[-/](\d\d)[T ](\d\d):(\d\d):(\d\d)(?:[.,](\d{1,9}))?(?: ?(Z|UTC|GMT|[+-]\d\d:?\d\d))?`)
	k8sStampKlog = regexp.MustCompile(`^[IWEF](\d\d)(\d\d) (\d\d):(\d\d):(\d\d)\.(\d+)`)
	k8sStampText = regexp.MustCompile(`^(?:\d+:[A-Z] )?"?(\d{1,2})[ /]([A-Z][a-z]{2})[ /](\d{4})[ :](\d\d:\d\d:\d\d(?:\.\d+)?)`)
	k8sStampKey  = regexp.MustCompile(`"(?:ts|time|timestamp|@timestamp|t|T)"\s*:\s*(?:\{\s*"\$date"\s*:\s*)?("[^"]+"|\d+(?:\.\d+)?)`)
	k8sStampFmt  = regexp.MustCompile(`(?:^|\s)(?:time|ts)=("[^"]+"|\S+)`)
)

// k8sOwnTime is the time a line carries itself, in ns; 0 when it carries none. now gives klog's
// stamps their year.
func k8sOwnTime(s string, now time.Time) int64 {
	if len(s) > 8192 {
		s = s[:8192]
	}
	s = strings.TrimLeft(s, " ")
	if s == "" {
		return 0
	}
	if s[0] == '{' {
		if i := strings.Index(s, `"log":"`); i > 0 && (i == 1 || strings.HasPrefix(s, `{"file":`)) {
			return k8sOwnTime(strings.ReplaceAll(s[i+7:], `\"`, `"`), now)
		}
		m := k8sStampKey.FindStringSubmatch(s)
		if m == nil {
			return 0
		}
		return k8sStampValue(m[1], now)
	}
	if m := k8sStampISO.FindStringSubmatch(s); m != nil {
		var p [6]int
		for i := range p {
			p[i], _ = strconv.Atoi(m[i+1])
		}
		frac, _ := strconv.Atoi((m[7] + "000000000")[:9])
		off := 0
		if z := strings.ReplaceAll(m[8], ":", ""); len(z) == 5 {
			h, _ := strconv.Atoi(z[1:3])
			mi, _ := strconv.Atoi(z[3:5])
			if off = h*3600 + mi*60; z[0] == '-' {
				off = -off
			}
		}
		return time.Date(p[0], time.Month(p[1]), p[2], p[3], p[4], p[5], frac, time.UTC).UnixNano() - int64(off)*1e9
	}
	if m := k8sStampKlog.FindStringSubmatch(s); m != nil {
		t, err := time.Parse("2006-01-02 15:04:05", strconv.Itoa(now.UTC().Year())+"-"+m[1]+"-"+m[2]+" "+m[3]+":"+m[4]+":"+m[5]+"."+m[6])
		if err != nil {
			return 0
		}
		if t.Sub(now) > 48*time.Hour {
			t = t.AddDate(-1, 0, 0)
		}
		return t.UnixNano()
	}
	if m := k8sStampText.FindStringSubmatch(s); m != nil {
		if t, err := time.Parse("2 Jan 2006 15:04:05", strings.TrimLeft(m[1], "0")+" "+m[2]+" "+m[3]+" "+m[4]); err == nil {
			return t.UnixNano()
		}
	}
	if strings.Contains(s, "time=") || strings.Contains(s, "ts=") {
		if m := k8sStampFmt.FindStringSubmatch(s); m != nil {
			return k8sStampValue(m[1], now)
		}
	}
	return 0
}

func k8sStampValue(v string, now time.Time) int64 {
	if strings.HasPrefix(v, `"`) {
		return k8sOwnTime(strings.Trim(v, `"`), now)
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		switch {
		case f > 1e17:
			return int64(f)
		case f > 1e11:
			return int64(f * 1e6)
		case f > 1e8:
			return int64(f*1e6) * 1e3
		}
		return 0
	}
	return k8sOwnTime(v, now)
}

// ---------------------------------------------------------------- the catalogue

// k8sLogReader remembers what it learnt about one source from batch to batch: which program
// writes it, and the level the last line with a time had.
type k8sLogReader struct {
	name   string
	engine string
	last   string // the level continuation lines take
	since  int    // how many have taken it
	sample []string
	now    time.Time
}

// k8sLogEngine is the program that writes these lines, or "" when Log Summary knows none.
func k8sLogEngine(lines []string) string {
	e := lsSniffEngine(strings.Join(lines, "\n"))
	if e == pktEngineMySQL {
		// It is also the answer when nothing matched.
		for _, l := range lines {
			if lsMySQLHeader.MatchString(l) {
				return e
			}
		}
		return ""
	}
	if e == pktEngineK8sEvents {
		return ""
	}
	return e
}

// fill reads a batch of one source's rows, in order: structure, level, and the catalogue's word
// for each line it knows.
func (r *k8sLogReader) fill(rows []*k8sLogRow) {
	if len(rows) == 0 {
		return
	}
	inner := make([]string, len(rows))
	named := make([]bool, len(rows))
	for i, row := range rows {
		raw := row.Text
		in := k8sReadLine(raw)
		row.own = k8sOwnTime(raw, r.now)
		inner[i] = strings.ReplaceAll(in.inner, "\n", " ")
		row.Level = in.level
		named[i] = in.level != ""
		if in.json != nil {
			in.json.Message = k8sMaskLine(in.json.Message)
			for k := range in.json.Fields {
				f := &in.json.Fields[k]
				if k8sSecretKey.MatchString(f.K) && !k8sPlainSecretWord(f.V) {
					f.V = k8sMasked
				} else {
					f.V = k8sMaskLine(f.V)
				}
			}
			row.JSON = in.json
		}
		row.Text = k8sMaskLine(raw)
		row.done = true

		switch {
		case named[i]:
			r.last, r.since = row.Level, 0
		case row.own == 0 && r.last != "" && r.since < 80 && !strings.HasPrefix(raw, "+"):
			// A stack trace, or the rest of a report: it belongs to the line above.
			row.Level = r.last
			r.since++
		case k8sPGMore.MatchString(raw) && r.last != "":
			row.Level = r.last // PostgreSQL's DETAIL and STATEMENT lines
		default:
			row.Level = k8sLevelInfo
			if row.own != 0 {
				r.last = ""
			}
		}
	}
	if r.engine == "" {
		if r.sample = append(r.sample, inner...); len(r.sample) > 800 {
			r.sample = r.sample[len(r.sample)-800:]
		}
		if r.engine = k8sLogEngine(r.sample); r.engine != "" {
			r.sample = nil
		}
	}
	if r.engine == "" {
		return
	}
	_, events, _ := lsBuildSource(0, lsInput{Name: r.name, Engine: r.engine, Data: []byte(strings.Join(inner, "\n"))})
	for _, e := range events {
		if e.Line < 1 || e.Line > len(rows) || e.Label == lsLabelEndedSilently || e.Label == "Shutdown did not finish" {
			continue
		}
		row := rows[e.Line-1]
		if e.Class == lsClassOther || e.Label == "" {
			continue // kept for its level alone, which the line has told already
		}
		was := row.Level
		switch e.Sev {
		case lsSevBad:
			row.Level = k8sLevelError
		case lsSevWarn:
			row.Level = k8sLevelWarn
		default:
			row.Level = k8sLevelInfo
		}
		row.Read = &k8sLogReading{Label: k8sMaskLine(e.Label), Meaning: k8sMaskLine(e.Meaning)}
		// Its continuation lines were given the level the line had.
		for i := e.Line; i < len(rows) && !named[i] && rows[i].own == 0 && rows[i].Level == was; i++ {
			rows[i].Level = row.Level
		}
	}
}

func k8sPlainSecretWord(v string) bool {
	switch strings.ToLower(v) {
	case "", "yes", "no", "true", "false":
		return true
	}
	return false
}

// k8sLogLineMax is the most of one line that is kept.
const k8sLogLineMax = 16 << 10

func k8sCutLine(s string) (string, bool) {
	if len(s) <= k8sLogLineMax {
		return strings.ToValidUTF8(s, "\uFFFD"), false
	}
	n := k8sLogLineMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.ToValidUTF8(s[:n], "\uFFFD"), true
}
