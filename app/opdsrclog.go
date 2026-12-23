package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"math"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opdsrclog.go: from a line of an operator's log to the statement that wrote it, and to the ones
// that wrapped its error. The texts are read out of the source once; what a run fills in is a gap
// in them.

type opdLogText struct {
	file  *opdSrcFile
	fn    *opdSrcFunc
	line  int
	kind  string   // log | wrap | event
	level string   // info | error | debug | warn, for kind log
	parts []string // the constant parts, a gap between two
	keys  []string // the names of its values, for kind log
	fixed int      // letters in parts
}

// opdSrcLogCalls: what logs, and which argument is the message.
var opdSrcLogCalls = map[string]struct {
	level string
	arg   int
}{
	"Info": {"info", 0}, "Infof": {"info", 0}, "Infow": {"info", 0}, "Infoln": {"info", 0}, "InfoS": {"info", 0},
	"Error": {"error", 1}, "Errorw": {"error", 0}, "Errorln": {"error", 0}, "ErrorS": {"error", 1}, "Errorf": {"error", 0},
	"Debug": {"debug", 0}, "Debugf": {"debug", 0}, "Debugw": {"debug", 0},
	"Warn": {"warn", 0}, "Warnf": {"warn", 0}, "Warnw": {"warn", 0}, "Warning": {"warn", 0}, "Warningf": {"warn", 0},
	"Print": {"", 0}, "Printf": {"", 0}, "Println": {"", 0},
	"Fatal": {"error", 0}, "Fatalf": {"error", 0}, "Fatalln": {"error", 0}, "Panicf": {"error", 0},
	"Event": {"event", 3}, "Eventf": {"event", 3},
}

var opdSrcWrapCalls = map[string]int{"Wrap": 1, "Wrapf": 1, "WithMessage": 1, "WithMessagef": 1, "New": 0, "Errorf": 0}

func (ix *opdSourceIndex) readTexts(f *opdSrcFile) []*opdLogText {
	var out []*opdLogText
	at := 0
	ast.Inspect(f.ast, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := ast.Unparen(c.Fun).(*ast.SelectorExpr)
		if !ok {
			return true
		}
		t := &opdLogText{file: f, line: f.line(c.Pos())}
		pkg := ""
		if id, ok := sel.X.(*ast.Ident); ok && !opdSrcLocal(f.ast, id) {
			pkg = f.importOf(ix, id.Name)
		}
		arg := -1
		if i, ok := opdSrcWrapCalls[sel.Sel.Name]; ok && (pkg == "fmt" || strings.HasSuffix(pkg, "errors")) {
			t.kind, arg = "wrap", i
		} else if pkg == "fmt" || strings.HasSuffix(pkg, "errors") {
			return true
		} else if l, ok := opdSrcLogCalls[sel.Sel.Name]; ok {
			t.kind, t.level, arg = "log", l.level, l.arg
			if l.level == "event" {
				t.kind = "event"
				if arg = len(c.Args) - 1; sel.Sel.Name == "Eventf" {
					arg = 3
				}
			} else if sel.Sel.Name == "Error" && len(c.Args) == 1 {
				arg = 0
			}
		}
		if arg < 0 || arg >= len(c.Args) {
			return true
		}
		format := strings.HasSuffix(sel.Sel.Name, "f")
		t.parts = ix.textOf(f, c.Args[arg], format, 0)
		if t.kind == "wrap" {
			t.parts = opdSrcTrimCause(t.parts)
		}
		if t.kind == "log" && len(t.parts) > 0 {
			last := &t.parts[len(t.parts)-1]
			*last = strings.TrimRight(*last, "\n")
			if t.level == "" { // log.Printf("[ERROR] …")
				switch l := strings.ToLower(t.parts[0]); {
				case strings.HasPrefix(l, "[error]"), strings.HasPrefix(l, "error"):
					t.level = "error"
				default:
					t.level = "info"
				}
			}
			if !format {
				for i := arg + 1; i < len(c.Args); i += 2 {
					if k := ix.textOf(f, c.Args[i], false, 0); len(k) == 1 {
						t.keys = append(t.keys, k[0])
					}
				}
			}
		}
		for _, p := range t.parts {
			t.fixed += len(strings.TrimSpace(p))
		}
		if t.fixed < 3 {
			return true
		}
		for at < len(f.fns) && f.fns[at].End < t.line {
			at++
		}
		if at < len(f.fns) && f.fns[at].Line <= t.line {
			t.fn = f.fns[at]
		}
		out = append(out, t)
		return true
	})
	return out
}

var opdSrcVerb = regexp.MustCompile(`%[-+# 0]*(\[\d+\])?[\d.*]*[a-zA-Z%]`)

// textOf is a string expression as its constant parts: "get secret %s" with format, "a" + b, a
// constant's name, fmt.Sprintf. A gap at an end is an empty part.
func (ix *opdSourceIndex) textOf(f *opdSrcFile, e ast.Expr, format bool, depth int) []string {
	if depth > 8 {
		return []string{"", ""}
	}
	switch e := e.(type) {
	case *ast.ParenExpr:
		return ix.textOf(f, e.X, format, depth+1)
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			break
		}
		s, err := strconv.Unquote(e.Value)
		if err != nil {
			break
		}
		if !format {
			return []string{s}
		}
		var parts []string
		cur, from := "", 0
		for _, m := range opdSrcVerb.FindAllStringIndex(s, -1) {
			cur += s[from:m[0]]
			if s[m[0]:m[1]] == "%%" {
				cur += "%"
			} else {
				parts, cur = append(parts, cur), ""
			}
			from = m[1]
		}
		return append(parts, cur+s[from:])
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			break
		}
		a, b := ix.textOf(f, e.X, format, depth+1), ix.textOf(f, e.Y, format, depth+1)
		out := append([]string{}, a...)
		out[len(out)-1] += b[0]
		return append(out, b[1:]...)
	case *ast.CallExpr:
		s, ok := e.Fun.(*ast.SelectorExpr)
		if ok && s.Sel.Name == "Sprintf" && len(e.Args) > 0 {
			return ix.textOf(f, e.Args[0], true, depth+1)
		}
		if in, is := ast.Unparen(opdSrcOn(s)).(*ast.CallExpr); is && s.Sel.Name == "Error" { // errors.Wrap(err, "…").Error()
			if w, ok := in.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(w.Sel.Name, "Wrap") && len(in.Args) > 1 {
				p := append([]string{}, ix.textOf(f, in.Args[1], w.Sel.Name == "Wrapf", depth+1)...)
				p[len(p)-1] += ": "
				return append(p, "")
			}
		}
	case *ast.Ident:
		if !opdSrcLocal(f.ast, e) {
			if v := f.pkg.vals[e.Name]; v != nil && v.konst && v.i < len(v.spec.Values) {
				return ix.textOf(v.file, v.spec.Values[v.i], format, depth+1)
			}
		}
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok && !opdSrcLocal(f.ast, id) {
			if p := ix.pkgs[f.importOf(ix, id.Name)]; p != nil {
				if v := p.vals[e.Sel.Name]; v != nil && v.konst && v.i < len(v.spec.Values) {
					return ix.textOf(v.file, v.spec.Values[v.i], format, depth+1)
				}
			}
		}
	}
	return []string{"", ""}
}

func opdSrcOn(s *ast.SelectorExpr) ast.Expr {
	if s == nil {
		return nil
	}
	return s.X
}

// opdSrcTrimCause takes the wrapped error off the end: "get primary: %w" says "get primary".
func opdSrcTrimCause(p []string) []string {
	for len(p) > 1 && p[len(p)-1] == "" && strings.HasSuffix(strings.TrimRight(p[len(p)-2], " "), ":") {
		p = append([]string{}, p[:len(p)-1]...)
		p[len(p)-1] = strings.TrimRight(p[len(p)-1], ": ")
	}
	return p
}

// pattern is the text as one would read it.
func (t *opdLogText) pattern() string { return strings.Join(t.parts, "…") }

// match says how much of s the text covers from its start: end is where it stops. A gap at the end
// reaches to the next ": " when cause is allowed to follow.
func (t *opdLogText) match(s string, cause bool) (end int, ok bool) {
	if !strings.HasPrefix(s, t.parts[0]) {
		return 0, false
	}
	at := len(t.parts[0])
	for i, p := range t.parts[1:] {
		last := i == len(t.parts)-2
		if p == "" {
			if last {
				if j := strings.Index(s[at:], ": "); cause && j >= 0 {
					return at + j, true
				}
				return len(s), true
			}
			continue
		}
		j := strings.Index(s[at:], p)
		if last && !cause {
			j = strings.LastIndex(s[at:], p)
		}
		if j < 0 {
			return 0, false
		}
		at += j + len(p)
	}
	return at, true
}

// ---------------------------------------------------------------- a line, taken apart

type opdLineRead struct {
	Msg    string
	Err    string
	Level  string
	Caller string // file:line, when the line says it
	Kind   string // the resource its controller handles
	RID    string
	Keys   map[string]bool
	Frames []string // file:line, of a stack in it; the ones of the error itself in Origin
	Origin []string
	bare   bool // no structure: the text may be a message or an error
}

var (
	opdLineStack   = regexp.MustCompile(`([\w./\-@!+~]+\.go):(\d+)`)
	opdLineTime    = regexp.MustCompile(`^\s*(?:\[[^\]]*\]\s+)?\d{4}[-/]\d\d[-/]\d\d[T ]\d\d:\d\d:\d\d[.,\d]*(?:Z|[+-]\d\d:?\d\d)?\s+`)
	opdLinePod     = regexp.MustCompile(`^\[(?:pod/)?[\w.\-]+/[\w.\-]+\]\s+`)
	opdLineLevel   = regexp.MustCompile(`^(?i:\x1b\[\d+m)?(DEBUG|INFO|WARN|WARNING|ERROR|DPANIC|PANIC|FATAL|debug|info|warn|error)(?:\x1b\[0m)?\s+`)
	opdLineKlog    = regexp.MustCompile(`^([IWEF])\d{4} \d\d:\d\d:\d\d\.\d+\s+\d+ ([\w.\-]+\.go:\d+)\] ?`)
	opdLinePlace   = regexp.MustCompile(`^([\w.\-/]+\.go:\d+):? +`)
	opdLineLogfmt  = regexp.MustCompile(`([\w.\-/]+)=("(?:[^"\\]|\\.)*"|\S*)`)
	opdLineAnsi    = regexp.MustCompile(`\x1b\[[\d;]*m`)
	opdLineFunc    = regexp.MustCompile(`\.(\w+)(?:\.func[\d.]+|\.gowrap\d+)*(?:\([^()]*\))?$`) // the name at the end of pkg.(*T).Name(…)
	opdLineStarted = regexp.MustCompile(`^[a-zA-Z0-9_.\-/]+$`)
)

// opdReadLine takes a line of an operator's log apart: JSON, zap's console format, logrus' text,
// klog, or plain words. Lines below the first are its stack.
func opdReadLine(text string) opdLineRead {
	r := opdLineRead{Keys: map[string]bool{}}
	text = strings.TrimSpace(opdLineAnsi.ReplaceAllString(text, ""))
	line, more, _ := strings.Cut(text, "\n")
	r.Frames = opdLineFrames(more)
	line = opdLinePod.ReplaceAllString(line, "")
	fields := func(js string) bool {
		var m map[string]any
		if json.Unmarshal([]byte(js), &m) != nil {
			return false
		}
		for k, v := range m {
			s, isText := v.(string)
			switch k {
			case "msg", "message", "M":
				r.Msg = s
				continue
			case "error", "err":
				if s != "" {
					r.Err = s
				}
			case "level", "L", "severity":
				r.Level = strings.ToLower(s)
			case "caller", "C":
				r.Caller = s
			case "file":
				if opdLineStack.MatchString(s) {
					r.Caller = s
				}
			case "controllerKind":
				r.Kind = s
			case "reconcileID":
				r.RID = s
			case "stacktrace", "S":
				r.Frames = append(r.Frames, opdLineFrames(s)...)
			case "errorVerbose":
				r.Origin = opdLineFrames(s)
			}
			if !isText || !strings.HasPrefix(k, "error") {
				r.Keys[k] = true
			}
		}
		return true
	}
	// kubectl logs --timestamps puts a time before a line that has its own.
	if t := opdLineTime.FindString(line); t != "" {
		line = line[len(t):]
	}
	if strings.HasPrefix(line, "{") && fields(line) && r.Msg != "" {
		return r
	}
	if t := opdLineTime.FindString(line); t != "" {
		line = line[len(t):]
	}
	if m := opdLineKlog.FindStringSubmatch(line); m != nil {
		r.Level = map[string]string{"I": "info", "W": "warn", "E": "error", "F": "error"}[m[1]]
		r.Caller, line = m[2], line[len(m[0]):]
		if s, err := strconv.QuotedPrefix(line); err == nil {
			r.Msg, _ = strconv.Unquote(s)
			opdLinePairs(line[len(s):], &r)
			return r
		}
		r.Msg, r.bare = line, true
		return r
	}
	if strings.Contains(line, "msg=") && strings.Contains(line, "level=") {
		opdLinePairs(line, &r)
		if r.Msg != "" {
			return r
		}
	}
	if m := opdLinePlace.FindStringSubmatch(line); m != nil { // Go's own logger: "packets.go:58 read tcp …"
		r.Caller, r.Msg, r.bare = m[1], line[len(m[0]):], true
		return r
	}
	m := opdLineLevel.FindStringSubmatch(line)
	if m == nil {
		r.bare, r.Msg = true, line
		return r
	}
	r.Level = strings.ToLower(m[1])
	line = line[len(m[0]):]
	for i := 0; i < len(line); i++ { // the values, as JSON at the end
		if line[i] == '{' && (i == 0 || line[i-1] == '\t' || line[i-1] == ' ') && fields(line[i:]) {
			line = line[:i]
			break
		}
	}
	parts := strings.Split(strings.TrimRight(line, "\t "), "\t")
	if len(parts) > 1 {
		if opdLineStarted.MatchString(parts[0]) { // a logger's name
			parts = parts[1:]
		}
		if len(parts) > 1 && opdLineStack.MatchString(parts[0]) {
			r.Caller, parts = parts[0], parts[1:]
		}
	} else {
		r.bare = true // tabs turned into blanks: a logger's name may stand before the message
	}
	if r.Msg == "" {
		r.Msg = strings.TrimSpace(strings.Join(parts, "\t"))
	}
	return r
}

func opdLinePairs(s string, r *opdLineRead) {
	for _, m := range opdLineLogfmt.FindAllStringSubmatch(s, -1) {
		v := m[2]
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		}
		switch m[1] {
		case "msg":
			r.Msg = v
		case "err", "error":
			r.Err = v
		case "level":
			r.Level = v
		case "file":
			r.Origin = append(r.Origin, v) // logrus in the PostgreSQL operator: where the error was made
		case "reconcileID":
			r.RID = v
		case "controllerKind":
			r.Kind = v
		default:
			r.Keys[m[1]] = true
		}
	}
}

// opdLineFrames are the places of a stack as "file:line function", the function as the line above names it.
func opdLineFrames(s string) []string {
	var out []string
	above := ""
	for _, l := range strings.Split(s, "\n") {
		m := opdLineStack.FindStringSubmatch(l)
		if m == nil {
			above = strings.TrimSpace(l)
			continue
		}
		at := m[1] + ":" + m[2]
		if m := opdLineFunc.FindStringSubmatch(above); m != nil {
			at += " " + m[1]
		}
		if out, above = append(out, at), ""; len(out) == 200 {
			break
		}
	}
	return out
}

// ---------------------------------------------------------------- from the line to the code

type opdLogMatch struct {
	File  string  `json:"file"`
	Line  int     `json:"line"`
	Func  string  `json:"func"`
	Text  string  `json:"text"`
	Score float64 `json:"score"`
	Kind  string  `json:"kind"` // wrote | wrapped | stack | event | text | library
	Says  string  `json:"says"` // in words, why it is offered
}

// ownFrame is one of the operator's files for a path in a stack: /go/src/…/pkg/x.go, or cut short.
func (ix *opdSourceIndex) ownFrame(s string) (file string, line int) {
	s, _, _ = strings.Cut(s, " ")
	p, n, ok := strings.Cut(s, ":")
	if !ok || strings.Contains(p, "@v") || strings.Contains(p, "/usr/local/go/") {
		return "", 0
	}
	line, _ = strconv.Atoi(n)
	for q := p; ; {
		if f := ix.files[q]; f != nil && f.pkg != nil {
			return q, line
		}
		_, rest, ok := strings.Cut(q, "/")
		if !ok {
			break
		}
		q = rest
	}
	found := "" // "pxc/controller.go", as zap shortens it
	for _, f := range ix.order {
		if strings.HasSuffix(f, "/"+strings.TrimPrefix(p, "/")) {
			if found != "" {
				return "", 0
			}
			found = f
		}
	}
	return found, line
}

// joined says how surely the error wrapped at a line of one function came out of another: 1 when the
// call just before that line is to it, less when it is called somewhere else in there, or by one of
// the operator's own functions in between. 0: not that one can see.
func (ix *opdSourceIndex) joined(from *opdSrcFunc, line int, to *opdSrcFunc) float64 {
	if from == nil || to == nil {
		return 0
	}
	if from == to {
		return 0.8
	}
	best := 0.0
	var last *opdSrcCall // the call whose error it is
	for i := range from.calls {
		c := &from.calls[i]
		if c.name == to.Name {
			best = 0.7
		}
		if n := int(c.line); n <= line && n >= line-12 && !strings.HasSuffix(c.pkg, "errors") && c.pkg != "fmt" && (c.own || c.pkg != "" || !opdSrcQuiet[c.name]) && len(ix.named[c.name]) > 0 {
			last = c
		}
	}
	through := func(name string) bool {
		l := ix.named[name]
		if len(l) > 8 {
			return false // Get, String: says nothing
		}
		for _, mid := range l {
			for _, d := range mid.calls {
				if d.name == to.Name {
					return true
				}
			}
		}
		return false
	}
	if last != nil {
		if last.name == to.Name {
			return 1
		}
		if through(last.name) {
			return max(best, 0.9)
		}
	}
	if best > 0 {
		return best
	}
	for _, c := range from.calls {
		if through(c.name) {
			return 0.6
		}
	}
	return 0
}

// opdSrcQuiet are methods that stand in a condition or in the words of a message, not before an error.
var opdSrcQuiet = map[string]bool{"String": true, "Error": true, "GetName": true, "GetNamespace": true, "Info": true}

// FromLog finds the code behind a line, best first.
func (ix *opdSourceIndex) FromLog(text string) ([]opdLogMatch, opdLineRead) {
	r := opdReadLine(text)
	best := map[string]*opdLogMatch{}
	put := func(f *opdSrcFile, fn *opdSrcFunc, line int, score float64, kind, says string) {
		key := f.path + ":" + strconv.Itoa(line)
		if m := best[key]; m != nil {
			if m.Score >= score {
				m.Score = math.Min(m.Score+2, 130) // two reasons are better than one
				return
			}
		}
		m := &opdLogMatch{File: f.path, Line: line, Text: strings.TrimSpace(f.lineText(line)), Score: score, Kind: kind, Says: says}
		if fn != nil {
			m.Func = fn.Spec
		}
		best[key] = m
	}
	at := func(frames []string, score float64, says string) {
		n := 0
		for _, s := range frames {
			file, line := ix.ownFrame(s)
			if file == "" || line <= 0 || n >= 4 {
				continue
			}
			fn, says, score := ix.at(file, line), says, score-float64(n)*12
			// Another release of the operator has other line numbers: its function is still found by name.
			if _, name, ok := strings.Cut(s, " "); ok && (fn == nil || fn.Name != name) {
				fn = nil
				for _, x := range ix.named[name] {
					if x.File == file {
						fn = x
					}
				}
				if fn == nil {
					continue
				}
				line, score = fn.Line, score-30
				says += " The line was written by another release, so this is where the function begins here."
			}
			put(ix.files[file], fn, line, score, "stack", says)
			n++
		}
	}
	if r.Caller != "" && ix.saysThere(r) {
		at([]string{r.Caller}, 125, "The line names this place itself.")
	}
	at(r.Frames, 118, "In the stack under the line.")
	at(r.Origin, 108, "Where the error was made, by its own stack.")
	ix.matchMsg(r, put)
	errs := r.Err
	if r.bare || errs == "" {
		// fmt.Println(err), a status message, or an error put into the message.
		errs = strings.TrimSpace(r.Msg + "\x00" + errs)
	}
	for _, e := range strings.Split(errs, "\x00") {
		ix.matchErr(strings.TrimSpace(e), put)
	}
	out := make([]opdLogMatch, 0, len(best))
	for _, m := range best {
		out = append(out, *m)
	}
	if len(out) == 0 {
		out = ix.matchAny(r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	if len(out) > 0 { // far below the best is noise
		n, top := 0, out[0].Score
		for n < len(out) && n < 12 && out[n].Score >= top*0.35 {
			out[n].Score = math.Min(100, math.Round(out[n].Score*10)/10)
			n++
		}
		out = out[:n]
	}
	return out, r
}

// saysThere is false when the place a line names holds other words here, and the line's own words are
// written somewhere else: the line comes from another release.
func (ix *opdSourceIndex) saysThere(r opdLineRead) bool {
	file, line := ix.ownFrame(r.Caller)
	elsewhere := false
	for _, t := range ix.texts {
		if t.kind == "wrap" {
			continue
		}
		end, ok := t.match(r.Msg, false)
		if !ok || end < len(r.Msg) {
			continue
		}
		if t.file.path == file && line >= t.line-1 && line <= t.line+8 {
			return true
		}
		elsewhere = true
	}
	return !elsewhere
}

type opdPutMatch func(f *opdSrcFile, fn *opdSrcFunc, line int, score float64, kind, says string)

func (ix *opdSourceIndex) matchMsg(r opdLineRead, put opdPutMatch) {
	msg := strings.TrimSpace(r.Msg)
	if msg == "" {
		return
	}
	texts := []string{msg}
	if name, rest, ok := strings.Cut(msg, " "); ok && r.bare && opdLineStarted.MatchString(name) {
		texts = append(texts, strings.TrimSpace(rest))
	}
	for i, s := range texts {
		for _, t := range ix.texts {
			if t.kind == "wrap" {
				continue
			}
			end, ok := t.match(s, false)
			if !ok || t.fixed < 4 {
				continue
			}
			score := 100.0
			says := "Writes exactly this message."
			switch {
			case len(t.parts) > 1:
				share := float64(t.fixed) / float64(max(1, len(s)))
				if share < 0.15 || t.fixed < 6 {
					continue
				}
				score = 62 + 33*math.Min(1, share)
				says = "Writes this message, with the values filled in."
				if end < len(s) {
					score -= 15
				}
			case end < len(s):
				if !r.bare || (s[end] != ' ' && s[end] != ':') || t.fixed < 8 {
					continue
				}
				score = 45 + 40*float64(end)/float64(len(s))
				says = "The line starts with this message."
			}
			score -= float64(i) * 3
			if t.kind == "event" {
				score -= 25
				says = "Records an event with this text."
			}
			if r.Level != "" && t.level != "" && t.kind == "log" && (r.Level == "error") != (t.level == "error") {
				score -= 15
			}
			hit := 0
			for _, k := range t.keys {
				if r.Keys[k] {
					hit++
				} else if len(r.Keys) > 0 {
					score -= 6
				}
			}
			score += float64(min(hit*3, 9))
			if p := ix.kinds[r.Kind]; p != "" && t.fn != nil && t.fn.Pkg == p {
				score += 6
			}
			kind := "wrote"
			if t.kind == "event" {
				kind = "event"
			}
			put(t.file, t.fn, t.line, score, kind, says)
		}
	}
}

// matchErr reads an error as the chain it was wrapped into, outermost first, and prefers the places
// that call one another. The innermost is the closest to what went wrong.
func (ix *opdSourceIndex) matchErr(e string, put opdPutMatch) {
	if e == "" {
		return
	}
	type link struct {
		t        *opdLogText
		up, down float64
		share    float64 // how much of the words it covers are its own, not filled in
	}
	var levels [][]*link
	for at := 0; at < len(e); {
		var here []*link
		for _, t := range ix.texts {
			if t.kind != "wrap" || t.fixed < 3 {
				continue
			}
			end, ok := t.match(e[at:], true)
			if !ok {
				continue
			}
			rest := e[at+end:]
			if rest != "" && !strings.HasPrefix(rest, ": ") && !strings.HasPrefix(rest, "\n") && !strings.HasPrefix(rest, "; ") {
				continue
			}
			if len(t.parts) > 1 && t.fixed < 4 {
				continue
			}
			here = append(here, &link{t: t, share: math.Min(1, float64(t.fixed)/float64(max(1, end)))})
		}
		if len(here) > 0 {
			levels = append(levels, here)
		}
		i := strings.Index(e[at:], ": ")
		if i < 0 || len(levels) > 12 {
			break
		}
		at += i + 2
	}
	for i, l := range levels {
		for _, x := range l {
			for j := i - 1; j >= 0 && j >= i-2; j-- {
				for _, y := range levels[j] {
					if w := ix.joined(y.t.fn, y.t.line, x.t.fn); w > 0 && y.up+w > x.up {
						x.up = y.up + w
					}
				}
			}
		}
	}
	for i := len(levels) - 1; i >= 0; i-- {
		for _, x := range levels[i] {
			for j := i + 1; j < len(levels) && j <= i+2; j++ {
				for _, y := range levels[j] {
					if w := ix.joined(x.t.fn, x.t.line, y.t.fn); w > 0 && y.down+w > x.down {
						x.down = y.down + w
					}
				}
			}
		}
	}
	for i, l := range levels {
		top := 0.0
		for _, x := range l {
			top = max(top, x.up+x.down)
		}
		for _, x := range l {
			if x.up+x.down < top-0.01 {
				continue // the same words somewhere the chain does not go
			}
			share := math.Min(1, float64(x.t.fixed)/12)
			score := 50 + 4*share + 7*min(top, 3) + 17*float64(i+1)/float64(len(levels))
			if len(l) > 6 && top == 0 {
				score -= 20 // many places say this
			}
			if top == 0 && len(x.t.parts) > 1 && x.t.fixed < 12 {
				score -= 40 * (1 - x.share) // "create %s" fits nearly anything
			}
			says := "Wrapped the error with these words."
			if i == len(levels)-1 {
				says = "The innermost of the operator's own words in the error: the closest to what went wrong."
			}
			put(x.t.file, x.t.fn, x.t.line, score, "wrapped", says)
		}
	}
}

// matchAny looks for the longest plain stretch of the message anywhere in the source.
func (ix *opdSourceIndex) matchAny(r opdLineRead) []opdLogMatch {
	var out []opdLogMatch
	for i, words := range k8sCodeWords(r.Msg, []string{r.Err}) {
		for _, p := range ix.order {
			f := ix.files[p]
			if f.pkg == nil {
				continue
			}
			for at := 0; len(out) < 12; {
				j := strings.Index(f.src[at:], words)
				if j < 0 {
					break
				}
				at += j
				n := 1 + strings.Count(f.src[:at], "\n")
				at += len(words)
				t := strings.TrimSpace(f.lineText(n))
				if strings.HasPrefix(t, "//") {
					continue
				}
				m := opdLogMatch{File: p, Line: n, Text: t, Score: 30 - float64(i), Kind: "text", Says: "These words are in the source here; which statement wrote the line is not certain."}
				if fn := ix.at(p, n); fn != nil {
					m.Func = fn.Spec
				}
				out = append(out, m)
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

var opdSrcLogs = regexp.MustCompile(`(?i)\b(k?log|print|info|warn|error|fatal|handleerror)\w*(\.\w+(\(\d\))?)*\(`)

// opdSrcCallerDeps are the libraries' statements at the "leaderelection.go:332" a line names. The
// file has no folder there, so only lines that log something are offered.
func (a *App) opdSrcCallerDeps(q *opdSrcReq, caller string) (out []opdLogMatch) {
	file, n, _ := strings.Cut(caller, ":")
	line, _ := strconv.Atoi(n)
	if file = path.Base(file); line <= 0 || !strings.HasSuffix(file, ".go") {
		return nil
	}
	res, err := a.opdSrcExec(q, fmt.Sprintf("find mod std -type f -name %s 2>/dev/null | head -n 60 | while read -r f; do printf '%%s:' \"$f\"; sed -n %dp \"$f\"; echo; done", shellQuote(file), line), 10*time.Second)
	if err != nil {
		return nil
	}
	for _, l := range strings.Split(res, "\n") {
		p, text, _ := strings.Cut(l, ":")
		if !opdSrcLogs.MatchString(text) || len(out) == 6 {
			continue
		}
		name := opdSrcDepName(p)
		m := opdLogMatch{File: name, Line: line, Text: strings.TrimSpace(text), Score: 80, Kind: "library", Says: "The line names this place itself. " + opdSrcLibraryNote(name)}
		if fn := q.ix.at(name, line); fn != nil {
			m.Func = fn.Spec
		}
		out = append(out, m)
	}
	for i := range out { // several files of that name
		out[i].Score = 80 / float64(len(out))
	}
	return out
}

// opdSrcLibraryNote says where a message that is not the operator's own comes from.
func opdSrcLibraryNote(file string) string {
	return "Written by a library (" + path.Dir(strings.TrimPrefix(file, "mod:")) + "), not by the operator's own code."
}
